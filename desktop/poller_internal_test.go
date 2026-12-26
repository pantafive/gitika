package desktop

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/signin"
)

// failingCredentials counts the reads, each of which fails.
type failingCredentials struct {
	TokenStore
	err   error
	reads int
}

type silentEvents struct{}

func (silentEvents) Emit(string, ...any) bool { return true }

func (c *failingCredentials) Credential(forge.AccountID) (signin.Credential, error) {
	c.reads++
	return signin.Credential{}, c.err
}

func TestAPersonWhoKeepsTheKeychainLockedIsAskedAgainOnlyForARefreshOfTheirOwn(t *testing.T) {
	for name, tt := range map[string]struct {
		err      error
		want     int
		isLocked bool
	}{
		"kept locked": {err: settings.ErrKeychainLocked, want: 1, isLocked: true},
		"unreadable":  {err: errors.New("no answer"), want: 6},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				tokens := &failingCredentials{err: tt.err}
				service := NewService(Dependencies{
					Now: time.Now, FetchTimeout: time.Minute, Logger: slog.New(slog.DiscardHandler), Tokens: tokens, Events: silentEvents{},
				})
				service.accounts = []*connectedAccount{newConnectedAccount(forge.Account{ID: "jane-doe", Forge: forge.GitHub, Login: "jane-doe"})}
				ctx, quit := context.WithCancel(t.Context())
				service.polls.Go(func() { service.run(ctx) })

				time.Sleep(5*accountPollInterval + time.Second)
				synctest.Wait()
				assert.Equal(t, tt.want, tokens.reads)
				assert.Equal(t, tt.isLocked, service.accounts[0].status(time.Now()).IsKeychainLocked)

				service.Refresh()
				synctest.Wait()
				assert.Equal(t, tt.want+1, tokens.reads)

				quit()
				service.polls.Wait()
			})
		})
	}
}
