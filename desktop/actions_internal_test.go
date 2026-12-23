package desktop

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/forge"
)

func TestMarkEachWaitsForAllInFlightRefusalsAndStopsAdmission(t *testing.T) {
	ids := []string{"1", "2", "3", "4", "5", "6"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started := make(chan string, len(ids))
	release := make(chan struct{})
	finished := make(chan BatchOutcome, 1)
	go func() {
		finished <- markEach(ctx, nil, ids, func(ctx context.Context, _ Provider, id string) error {
			started <- id
			select {
			case <-release:
				return errors.New("refused " + id)
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()

	var admitted []string
	for range 4 {
		select {
		case id := <-started:
			admitted = append(admitted, id)
		case <-ctx.Done():
			t.Fatal("four marks must run concurrently")
		}
	}
	require.ElementsMatch(t, ids[:4], admitted)
	select {
	case <-finished:
		t.Fatal("batch returned before its in-flight marks completed")
	default:
	}
	close(release)

	select {
	case outcome := <-finished:
		assert.Empty(t, outcome.Succeeded)
		assert.ElementsMatch(t, []BatchFailure{
			{ID: "1", Error: &Failure{Detail: "refused 1"}},
			{ID: "2", Error: &Failure{Detail: "refused 2"}},
			{ID: "3", Error: &Failure{Detail: "refused 3"}},
			{ID: "4", Error: &Failure{Detail: "refused 4"}},
		}, outcome.Failures)
		assert.Equal(t, ids[4:], outcome.Unattempted)
		assert.Empty(t, started, "unadmitted marks must not reach the provider")
	case <-ctx.Done():
		t.Fatal("batch did not collect its in-flight refusals")
	}
}

func TestMarkEachClassifiesEveryAdmittedSuccessAndRefusal(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	finished := make(chan BatchOutcome, 1)
	go func() {
		finished <- markEach(ctx, nil, []string{"1", "2", "3", "4"}, func(ctx context.Context, _ Provider, id string) error {
			started <- struct{}{}
			select {
			case <-release:
				if id == "2" {
					return forge.ErrUnauthorized
				}
				if id == "4" {
					return errors.New("forge unavailable")
				}
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	for range 4 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("four marks must run concurrently")
		}
	}
	close(release)

	select {
	case outcome := <-finished:
		assert.ElementsMatch(t, []string{"1", "3"}, outcome.Succeeded)
		assert.ElementsMatch(t, []BatchFailure{
			{ID: "2", Error: &Failure{Code: FailureTokenRejected, Detail: forge.ErrUnauthorized.Error()}}, {ID: "4", Error: &Failure{Detail: "forge unavailable"}},
		}, outcome.Failures)
		assert.Empty(t, outcome.Unattempted)
	case <-ctx.Done():
		t.Fatal("batch did not collect its in-flight results")
	}
}
