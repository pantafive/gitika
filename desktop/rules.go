package desktop

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"time"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"

	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/rulesfile"
)

type RulesStore interface {
	Path() string
	Read() ([]byte, error)
	Write(data []byte) error
	WriteSchema(schema []byte) error
	Watch(ctx context.Context, debounce time.Duration, changed func(), failed func(error)) (stopped <-chan error, err error)
}

type RulesFileStatus struct {
	Path string `json:"path"`
	// Error carries the line and column of a file that does not parse; the last good rules stay in force meanwhile.
	Error string `json:"error,omitempty"`
	// Revision moves whenever the file's content does; a save names the revision it edited.
	Revision uint64 `json:"revision"`
}

func (s *Service) agentVerdict(n inbox.Notification, client string) agentDelivery {
	s.mu.Lock()
	defer s.mu.Unlock()
	verdict := s.book.filter.DecideFor(n, rules.AudienceAgents)
	s.countAgentEvent(n, verdict.Rule)
	format := ""
	if client == "codex" {
		format = string(s.settings.Preferences.CodexDeliveryMode.Effective())
	}
	return agentDelivery{verdict: verdict, format: format}
}

func (s *Service) startRules(ctx context.Context) {
	if err := s.deps.Rules.WriteSchema(rulesfile.Schema()); err != nil {
		s.deps.Logger.Error("rules schema not written", "error", err)
	}
	if err := s.createRulesFile(); err != nil {
		s.deps.Logger.Error("rules file not created", "error", err)
	}
	s.reloadRules()
	failed := func(err error) { s.deps.Logger.Error("rules file watch failed", "error", err) }
	stopped, err := s.deps.Rules.Watch(ctx, s.deps.RulesDebounce, s.reloadRules, failed)
	if err != nil {
		failed(err)
		return
	}
	s.mu.Lock()
	s.rulesWatch = stopped
	s.mu.Unlock()
}

// A missing file is created with only its header, so there is a file to open in the editor from the start.
func (s *Service) createRulesFile() error {
	if _, err := s.deps.Rules.Read(); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return s.deps.Rules.Write(rulesfile.Render(nil))
}

func (s *Service) reloadRules() {
	s.writes.Lock()
	defer s.writes.Unlock()
	data, err := s.readRulesFile()
	if err != nil {
		s.deps.Logger.Error("rules file unreadable", "error", err)
		s.update(func() { s.book.problem = err.Error() })
		return
	}
	s.applyRulesFile(data)
}

// A deleted file means no rules rather than an error, so the next edit simply creates it again.
func (s *Service) readRulesFile() ([]byte, error) {
	data, err := s.deps.Rules.Read()
	if errors.Is(err, fs.ErrNotExist) {
		return rulesfile.Render(nil), nil
	}
	return data, err
}

// ruleBook is what the rules file last said. The file is the source of truth; rules and filter keep the last
// version that parsed.
type ruleBook struct {
	rules   []rules.Rule
	filter  rules.Filter
	hash    [32]byte
	hasHash bool
	// revision moves whenever the file's content does.
	revision uint64
	// problem says why the file, or a rule in it, does not apply.
	problem string
}

func (b *ruleBook) holds(sum [32]byte) bool {
	return b.hasHash && sum == b.hash
}

func (b *ruleBook) read(sum [32]byte, list []rules.Rule, err error, accounts []forge.Account) {
	b.hash, b.hasHash = sum, true
	b.revision++
	if err != nil {
		b.problem = err.Error()
		return
	}
	b.rules = list
	b.problem = ""
	b.compile(accounts)
}

// Rules name accounts by address, so the filter is rebuilt whenever accounts change too.
func (b *ruleBook) compile(accounts []forge.Account) {
	filter, err := rules.NewFilter(b.rules, accounts)
	if err != nil {
		b.problem = err.Error()
		return
	}
	b.filter = filter
}

// The caller holds writes. Content already applied is skipped, which absorbs the watch event an app write causes.
func (s *Service) applyRulesFile(data []byte) {
	sum := sha256.Sum256(data)
	s.mu.Lock()
	isKnown := s.book.holds(sum)
	s.mu.Unlock()
	if isKnown {
		return
	}
	file, err := rulesfile.ParseFile(data)
	if err != nil {
		s.deps.Logger.Warn("rules file does not parse, keeping the last good rules", "error", err)
	}
	for _, warning := range file.Warnings {
		s.deps.Logger.Warn("rules file metadata ignored", "warning", warning)
	}
	s.update(func() { s.book.read(sum, file.Rules, err, s.connectedAccounts()) })
}

// The caller holds mu.
func (s *Service) recompileFilter() {
	s.book.compile(s.connectedAccounts())
}

// The caller holds mu.
func (s *Service) connectedAccounts() []forge.Account {
	accounts := make([]forge.Account, 0, len(s.accounts))
	for _, candidate := range s.accounts {
		accounts = append(accounts, candidate.account)
	}
	return accounts
}

// The screen sends the whole list, so a save over a file it has not seen would undo a hand edit; it is refused.
func (s *Service) SaveRules(revision uint64, encoded string) error {
	list, err := rulesfile.Parse([]byte(`{"version":2,"rules":` + encoded + `}`))
	if err != nil {
		return fmt.Errorf("invalid rules: %w", err)
	}
	return s.editRules(rules.EditorPerson, func([]rules.Rule) ([]rules.Rule, error) {
		if s.currentRulesRevision() != revision {
			return nil, errRulesChanged
		}
		return list, nil
	})
}

func (s *Service) currentRulesRevision() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.book.revision
}

func (s *Service) OpenRulesFile() error {
	if err := s.deps.OpenFile(s.deps.Rules.Path()); err != nil {
		return fmt.Errorf("open rules file: %w", err)
	}
	return nil
}

// Every change from the Rules tab or an agent goes through here: the edit applies to the file as it is on disk now,
// written back through the codec so hand-written comments and order survive. editor becomes the author of the rules
// whose content the edit changes.
func (s *Service) editRules(editor string, edit func(current []rules.Rule) ([]rules.Rule, error)) error {
	s.writes.Lock()
	defer s.writes.Unlock()
	data, err := s.readRulesFile()
	if err != nil {
		return err
	}
	s.applyRulesFile(data)
	s.mu.Lock()
	broken, current := s.book.problem, slices.Clone(s.book.rules)
	s.mu.Unlock()
	if broken != "" {
		return errRulesFileBroken.withCause(errors.New(broken))
	}
	// The edit may change the list it gets in place; current stays what the file held, to tell what changed.
	list, err := edit(slices.Clone(current))
	if err != nil {
		return err
	}
	list = rules.Attribute(current, list, editor, s.deps.Now())
	if err := rules.Validate(list); err != nil {
		return fmt.Errorf("invalid rules: %w", err)
	}
	updated, err := rulesfile.Write(data, list)
	if err != nil {
		return fmt.Errorf("render rules: %w", err)
	}
	if bytes.Equal(data, updated) {
		return nil
	}
	latest, err := s.readRulesFile()
	if err != nil {
		return err
	}
	if !bytes.Equal(data, latest) {
		s.applyRulesFile(latest)
		return errRulesChanged
	}
	if err := s.deps.Rules.Write(updated); err != nil {
		actual, readErr := s.readRulesFile()
		if readErr == nil {
			s.applyRulesFile(actual)
		}
		return errors.Join(err, readErr)
	}
	s.applyRulesFile(updated)
	return nil
}
