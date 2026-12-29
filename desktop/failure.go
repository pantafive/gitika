package desktop

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/i18n"
)

// FailureCode identifies guidance owned by the application, independently of its language.
type FailureCode string

const (
	FailureTokenRejected             FailureCode = "token_rejected"
	FailureTokenEmpty                FailureCode = "token_empty"
	FailureTokenScope                FailureCode = "token_scope"
	FailureServerURL                 FailureCode = "server_url"
	FailureServerInsecure            FailureCode = "server_insecure"
	FailureDuplicateAccount          FailureCode = "duplicate_account"
	FailureUnknownAccount            FailureCode = "unknown_account"
	FailureUnsupportedLink           FailureCode = "unsupported_link"
	FailureLoginItemNeedsApproval    FailureCode = "login_item_needs_approval"
	FailureSignInUnavailable         FailureCode = "sign_in_unavailable"
	FailureSignInExpired             FailureCode = "sign_in_expired"
	FailureRulesFileBroken           FailureCode = "rules_file_broken"
	FailureRulesChanged              FailureCode = "rules_changed"
	FailureApprovalCleanupFailed     FailureCode = "approval_cleanup_failed"
	FailureAccountTokenCleanupFailed FailureCode = "account_token_cleanup_failed"
	FailureNoKeychain                FailureCode = "no_keychain"
	FailureUpdateLocation            FailureCode = "update_location"
	FailureUpdateFailed              FailureCode = "update_failed"
)

// Failure carries translatable guidance and unmodified technical diagnostics to the webview.
// A failure without a code is a technical diagnostic or an ordered group of causes.
type Failure struct {
	Code   FailureCode `json:"code,omitempty"`
	Forge  forge.Kind  `json:"forge,omitempty"`
	Detail string      `json:"detail,omitempty"`
	Causes []Failure   `json:"causes,omitempty"`
}

// needsSignIn tells a failure that lasts until the person signs in again.
func (f *Failure) needsSignIn() bool {
	return f != nil && (f.Code == FailureTokenRejected || f.Code == FailureSignInExpired || f.Code == FailureTokenScope)
}

type applicationError struct {
	code  FailureCode
	forge forge.Kind
	cause error
}

func (e *applicationError) Error() string {
	key := "error." + string(e.code)
	var message string
	if e.code == FailureSignInUnavailable {
		message = i18n.English.T(key, e.forge)
	} else {
		message = i18n.English.T(key)
	}
	if e.cause != nil {
		message += ": " + e.cause.Error()
	}
	return message
}

func (e *applicationError) Unwrap() error { return e.cause }

func (e *applicationError) Is(target error) bool {
	other, ok := target.(*applicationError)
	return ok && e.code == other.code
}

func (e *applicationError) withCause(cause error) *applicationError {
	return &applicationError{code: e.code, forge: e.forge, cause: cause}
}

// FailureOf returns a fresh wire tree, retaining nested application identities and diagnostics.
func FailureOf(err error) *Failure {
	if err == nil {
		return nil
	}
	var application *applicationError
	if !errors.As(err, &application) {
		return &Failure{Detail: err.Error()}
	}
	// Inspect this wrapper, not descendants: each joined branch owns a separate cause.
	switch problem := any(err).(type) {
	case *applicationError:
		failure := &Failure{Code: problem.code, Forge: problem.forge}
		if cause := FailureOf(problem.cause); cause != nil {
			if cause.Code == "" {
				failure.Detail, failure.Causes = cause.Detail, cause.Causes
			} else {
				failure.Causes = []Failure{*cause}
			}
		}
		return failure
	case interface{ Unwrap() []error }:
		causes := problem.Unwrap()
		failure := &Failure{Causes: make([]Failure, 0, len(causes))}
		for _, cause := range causes {
			if nested := FailureOf(cause); nested != nil {
				failure.Causes = append(failure.Causes, *nested)
			}
		}
		return failure
	case interface{ Unwrap() error }:
		// An opaque wrapper exposes no context separately from its full prose; do not parse it.
		return FailureOf(problem.Unwrap())
	default:
		return FailureOf(application)
	}
}

func failuresEqual(a, b Failure) bool {
	return a.Code == b.Code && a.Forge == b.Forge && a.Detail == b.Detail &&
		slices.EqualFunc(a.Causes, b.Causes, failuresEqual)
}

func cloneFailures(failures []Failure) []Failure {
	cloned := slices.Clone(failures)
	for index := range cloned {
		cloned[index].Causes = cloneFailures(cloned[index].Causes)
	}
	return cloned
}

// MarshalFailure lets Wails encode application guidance while retaining its default handling of other errors.
func MarshalFailure(err error) []byte {
	if _, ok := errors.AsType[*applicationError](err); !ok {
		return nil
	}
	encoded, _ := json.Marshal(FailureOf(err)) // Failure contains only JSON-safe values.
	return encoded
}

var (
	errTokenRejected             = &applicationError{code: FailureTokenRejected}
	errTokenEmpty                = &applicationError{code: FailureTokenEmpty}
	errTokenScope                = &applicationError{code: FailureTokenScope}
	errServerURL                 = &applicationError{code: FailureServerURL}
	errServerInsecure            = &applicationError{code: FailureServerInsecure}
	errDuplicateAccount          = &applicationError{code: FailureDuplicateAccount}
	errUnknownAccount            = &applicationError{code: FailureUnknownAccount}
	errUnsupportedLink           = &applicationError{code: FailureUnsupportedLink}
	errLoginItemNeedsApproval    = &applicationError{code: FailureLoginItemNeedsApproval}
	errSignInUnavailable         = &applicationError{code: FailureSignInUnavailable}
	errSignInExpired             = &applicationError{code: FailureSignInExpired}
	errRulesFileBroken           = &applicationError{code: FailureRulesFileBroken}
	errRulesChanged              = &applicationError{code: FailureRulesChanged}
	errApprovalCleanupFailed     = &applicationError{code: FailureApprovalCleanupFailed}
	errAccountTokenCleanupFailed = &applicationError{code: FailureAccountTokenCleanupFailed}
	errNoKeychain                = &applicationError{code: FailureNoKeychain}
	errUpdateLocation            = &applicationError{code: FailureUpdateLocation}
	errUpdateFailed              = &applicationError{code: FailureUpdateFailed}
)
