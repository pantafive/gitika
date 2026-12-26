package desktop

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/signin"
)

// slowForge answers a renewal after it takes.
type slowForge time.Duration

func (f slowForge) Refresh(ctx context.Context, _ string) (signin.Credential, error) {
	select {
	case <-time.After(time.Duration(f)):
		return signin.Credential{AccessToken: "fresh", RefreshToken: "next"}, nil
	case <-ctx.Done():
		return signin.Credential{}, ctx.Err()
	}
}

type unheardEvents struct{}

func (unheardEvents) Emit(string, ...any) bool { return false }

type keptCredentials map[forge.AccountID]signin.Credential

func (k keptCredentials) Credential(id forge.AccountID) (signin.Credential, error) { return k[id], nil }

func (k keptCredentials) DeleteCredential(id forge.AccountID) error { delete(k, id); return nil }

func (k keptCredentials) SetCredential(id forge.AccountID, credential signin.Credential) error {
	k[id] = credential
	return nil
}

func TestQuittingWaitsForARunningRenewalOfTheSignIn(t *testing.T) {
	for name, tt := range map[string]struct {
		renewal, quitting time.Duration
		kept              string
	}{
		"an answer after 20 seconds": {renewal: 20 * time.Second, quitting: 20 * time.Second, kept: "fresh"},
		"no answer":                  {renewal: time.Hour, quitting: 25 * time.Second, kept: "stale"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				account := forge.Account{ID: "jane-doe", Forge: forge.GitLab, Login: "jane-doe"}
				stale := signin.Credential{AccessToken: "stale", RefreshToken: "refresh", ExpiresAt: time.Now()}
				tokens := keptCredentials{account.ID: stale}
				service := NewService(Dependencies{
					Now: time.Now, FetchTimeout: 45 * time.Second, Logger: slog.New(slog.DiscardHandler), Tokens: tokens,
					Connect:    func(forge.Account, signin.Credential) Provider { return nil },
					Events:     unheardEvents{},
					Refreshers: map[forge.Kind]signin.Refresher{forge.GitLab: slowForge(tt.renewal)},
					Syncs:      settings.NewSyncFile(filepath.Join(t.TempDir(), "syncs.json")),
				})
				target := newConnectedAccount(account)
				service.accounts = []*connectedAccount{target}
				ctx, quit := context.WithCancel(t.Context())
				service.polls.Go(func() { _, _, _ = service.renew(ctx, target, stale) })
				synctest.Wait()

				quit()
				started := time.Now()
				require.NoError(t, service.ServiceShutdown())

				assert.Equal(t, tt.quitting, time.Since(started))
				assert.Equal(t, tt.kept, tokens[account.ID].AccessToken)
				service.polls.Wait()
			})
		})
	}
}
