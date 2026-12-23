package settings

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"
)

const (
	rulesFileName  = "rules.yaml"
	schemaFileName = "rules.schema.json"
)

// The rules file sits where command-line tools keep their configuration, not in the app's settings
// directory, so it is easy to find, edit and back up by hand.
func RulesDirectory(goos string, getenv func(string) string, home, app string) string {
	if base := getenv("XDG_CONFIG_HOME"); filepath.IsAbs(base) {
		return filepath.Join(base, app)
	}
	if goos == "windows" {
		return filepath.Join(getenv("APPDATA"), app)
	}
	return filepath.Join(home, ".config", app)
}

type RulesFile struct {
	directory string
}

func NewRulesFile(directory string) *RulesFile {
	return &RulesFile{directory: directory}
}

func (f *RulesFile) Path() string {
	return filepath.Join(f.directory, rulesFileName)
}

func (f *RulesFile) Read() ([]byte, error) {
	data, err := os.ReadFile(f.Path())
	if err != nil {
		return nil, fmt.Errorf("read rules: %w", err)
	}
	return data, nil
}

func (f *RulesFile) Write(data []byte) error {
	if err := writeAtomically(f.Path(), data); err != nil {
		return fmt.Errorf("write rules: %w", err)
	}
	return nil
}

func (f *RulesFile) WriteSchema(schema []byte) error {
	if err := writeAtomically(filepath.Join(f.directory, schemaFileName), schema); err != nil {
		return fmt.Errorf("write rules schema: %w", err)
	}
	return nil
}

// The directory is watched rather than the file: editors save by writing a new file and renaming it over the
// old one, which ends a watch on the file itself. Bursts of events within debounce become one call. Once ctx
// ends the watcher is closed and stopped delivers the outcome, so a caller can wait until nothing holds the
// directory any more.
func (f *RulesFile) Watch(
	ctx context.Context, debounce time.Duration, changed func(), failed func(error),
) (stopped <-chan error, err error) {
	if err := os.MkdirAll(f.directory, directoryMode); err != nil {
		return nil, fmt.Errorf("create rules directory: %w", err)
	}
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, fmt.Errorf("watch rules: %w", err)
	}
	if err := watcher.Add(f.directory); err != nil {
		return nil, errors.Join(fmt.Errorf("watch rules directory: %w", err), watcher.Close())
	}
	done := make(chan error, 1)
	go func() {
		follow(ctx, watcher, debounce, changed, failed)
		if err := watcher.Close(); err != nil {
			done <- fmt.Errorf("stop watching rules: %w", err)
		}
		close(done)
	}()
	return done, nil
}

func follow(ctx context.Context, watcher *fsnotify.Watcher, debounce time.Duration, changed func(), failed func(error)) {
	settle := time.NewTimer(debounce)
	settle.Stop()
	defer settle.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-settle.C:
			changed()
		case event, ok := <-watcher.Events:
			if !ok {
				return
			}
			if filepath.Base(event.Name) == rulesFileName {
				settle.Reset(debounce)
			}
		case err, ok := <-watcher.Errors:
			if !ok {
				return
			}
			failed(fmt.Errorf("watch rules: %w", err))
		}
	}
}
