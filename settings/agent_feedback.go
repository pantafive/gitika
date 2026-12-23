package settings

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/pantafive/gitika/agentfeedback"
)

func OpenAgentFeedback(path string, now func() time.Time) (*agentfeedback.Store, error) {
	data, err := os.ReadFile(path) //nolint:gosec // the app supplies its private feedback journal
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read agent feedback: %w", err)
	}
	// A crash can leave half of the final transaction. Earlier complete lines remain durable.
	if end := bytes.LastIndexByte(data, '\n') + 1; end < len(data) {
		if err := os.Truncate(path, int64(end)); err != nil {
			return nil, fmt.Errorf("recover agent feedback journal: %w", err)
		}
		data = data[:end]
	}
	return agentfeedback.Open(now, data, func(record []byte) error {
		return appendAgentFeedback(path, record)
	})
}

func appendAgentFeedback(path string, record []byte) (err error) {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, directoryMode); err != nil {
		return fmt.Errorf("create agent feedback directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, fileMode) //nolint:gosec // the app supplies its private feedback journal
	if err != nil {
		return fmt.Errorf("open agent feedback journal: %w", err)
	}
	defer func() {
		err = errors.Join(err, file.Close())
	}()
	before, err := file.Stat()
	if err != nil {
		return fmt.Errorf("stat agent feedback journal: %w", err)
	}
	if err = writeFeedbackRecord(file, record, before.Size(), directory); err != nil {
		return errors.Join(err, file.Truncate(before.Size()), file.Sync())
	}
	return nil
}

func writeFeedbackRecord(file *os.File, record []byte, previousSize int64, directory string) error {
	if _, err := file.Write(record); err != nil {
		return fmt.Errorf("append agent feedback record: %w", err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync agent feedback journal: %w", err)
	}
	if previousSize == 0 {
		return syncDirectory(directory)
	}
	return nil
}
