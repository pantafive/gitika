package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/forge"
)

func TestApplicationFailureKeepsIdentityAndUnderlyingDiagnostic(t *testing.T) {
	diagnostic := fmt.Errorf("GET /notifications: %w", forge.ErrUnauthorized)
	problem := describeForgeError(diagnostic)
	wrapped := fmt.Errorf("refresh account: %w", problem)

	require.ErrorIs(t, wrapped, forge.ErrUnauthorized)
	require.ErrorIs(t, wrapped, errTokenRejected)
	assert.Same(t, diagnostic, errors.Unwrap(problem))
	failure := FailureOf(wrapped)
	require.NotNil(t, failure)
	assert.Equal(t, FailureTokenRejected, failure.Code)
	assert.Equal(t, diagnostic.Error(), failure.Detail)
	failure.Code, failure.Detail = FailureTokenEmpty, "changed by consumer"
	assert.Equal(t, FailureTokenRejected, FailureOf(wrapped).Code)
	assert.Equal(t, diagnostic.Error(), FailureOf(wrapped).Detail)
}

func TestMarshalFailureOnlyOverridesApplicationErrors(t *testing.T) {
	diagnostic := errors.New("keychain access denied: -25293")
	assert.Nil(t, MarshalFailure(nil))
	assert.Nil(t, FailureOf(nil))
	assert.Nil(t, MarshalFailure(diagnostic))
	assert.Equal(t, &Failure{Detail: diagnostic.Error()}, FailureOf(diagnostic))

	problem := errAccountTokenCleanupFailed.withCause(diagnostic)
	var payload Failure
	require.NoError(t, json.Unmarshal(MarshalFailure(problem), &payload))
	assert.Equal(t, FailureAccountTokenCleanupFailed, payload.Code)
	assert.Equal(t, diagnostic.Error(), payload.Detail)
	require.ErrorIs(t, problem, diagnostic)
	require.ErrorIs(t, problem, errAccountTokenCleanupFailed)
}

func TestPartialSuccessRetainsNestedGuidanceAndOrderedDiagnostics(t *testing.T) {
	first := fmt.Errorf("DELETE /notifications/1: %w", forge.ErrUnauthorized)
	second := errors.New("DELETE /notifications/2: connection reset")
	problem := errApprovalCleanupFailed.withCause(errors.Join(describeForgeError(first), errUnknownAccount, second))

	var failure Failure
	require.NoError(t, json.Unmarshal(MarshalFailure(problem), &failure))
	assert.Equal(t, FailureApprovalCleanupFailed, failure.Code)
	require.Len(t, failure.Causes, 3)
	assert.Equal(t, FailureTokenRejected, failure.Causes[0].Code)
	assert.Equal(t, first.Error(), failure.Causes[0].Detail)
	assert.Equal(t, FailureUnknownAccount, failure.Causes[1].Code)
	assert.Empty(t, failure.Causes[2].Code)
	assert.Equal(t, second.Error(), failure.Causes[2].Detail)
	require.ErrorIs(t, problem, first)
	require.ErrorIs(t, problem, second)
	require.ErrorIs(t, problem, errUnknownAccount)
	require.ErrorIs(t, problem, errTokenRejected)
	require.ErrorIs(t, problem, errApprovalCleanupFailed)
	assert.Contains(t, problem.Error(), errUnknownAccount.Error())
	assert.Contains(t, problem.Error(), first.Error())
	assert.Contains(t, problem.Error(), second.Error())
}

func TestMixedJoinedFailuresPreserveRawBranchesAndForgeIdentity(t *testing.T) {
	first := errors.New(" transport:\n  remote closed the connection ")
	diagnostic := errors.New("device grant denied: access_denied")
	signIn := (&applicationError{code: FailureSignInUnavailable, forge: forge.GitLab}).withCause(diagnostic)
	rawGroup := errors.Join(errors.New("read rules: permission denied"), errors.New("close rules: input/output error"))
	problem := fmt.Errorf("refresh accounts: %w", errors.Join(first, signIn, rawGroup, errUnknownAccount))

	failure := FailureOf(problem)
	require.NotNil(t, failure)
	assert.Empty(t, failure.Code)
	require.Len(t, failure.Causes, 4)
	assert.Equal(t, first.Error(), failure.Causes[0].Detail)
	assert.Equal(t, FailureSignInUnavailable, failure.Causes[1].Code)
	assert.Equal(t, forge.GitLab, failure.Causes[1].Forge)
	assert.Equal(t, diagnostic.Error(), failure.Causes[1].Detail)
	assert.Equal(t, rawGroup.Error(), failure.Causes[2].Detail)
	assert.Equal(t, FailureUnknownAccount, failure.Causes[3].Code)
	require.ErrorIs(t, problem, diagnostic)
	require.ErrorIs(t, problem, errSignInUnavailable)

	failure.Causes[1].Forge = forge.GitHub
	failure.Causes[1].Detail = "changed by consumer"
	fresh := FailureOf(problem)
	assert.Equal(t, forge.GitLab, fresh.Causes[1].Forge)
	assert.Equal(t, diagnostic.Error(), fresh.Causes[1].Detail)
}

func TestRawOnlyFailureDiagnosticsStayExact(t *testing.T) {
	diagnostic := errors.New("forge response:\n  name: invalid\n\n retry-after: 20 ")
	for _, problem := range []error{
		diagnostic,
		fmt.Errorf("refresh account: %w", diagnostic),
		errors.Join(diagnostic, errors.New("close connection: EOF")),
	} {
		assert.Equal(t, &Failure{Detail: problem.Error()}, FailureOf(problem))
		assert.Nil(t, MarshalFailure(problem))
	}
}
