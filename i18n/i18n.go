// Package i18n holds the words the app shows outside the web view: the tray menu and system notifications. The
// frontend keeps its own catalog in frontend/src/lib/locales for the same languages.
package i18n

import "fmt"

type Language string

const English Language = "en"

type catalog struct {
	messages map[string]string
	// plural names the form a count takes, which picks the key.one or key.other message.
	plural func(n int) string
}

var catalogs = map[Language]catalog{
	English: {messages: english, plural: englishPlural},
}

// Resolve picks the preferred language when this build has it and the system's otherwise; an empty preference is
// the system's.
func Resolve(preferred string) Language {
	if _, ok := catalogs[Language(preferred)]; ok {
		return Language(preferred)
	}
	return system()
}

// With English alone there is nothing to detect; reading the OS locale belongs here once a second language ships.
func system() Language {
	return English
}

// T formats the message under key with args the way fmt does.
func (l Language) T(key string, args ...any) string {
	return fmt.Sprintf(l.message(key), args...)
}

// N formats the form of the message under key that fits n, with n as its first argument.
func (l Language) N(key string, n int, args ...any) string {
	return fmt.Sprintf(l.message(key+"."+l.catalog().plural(n)), append([]any{n}, args...)...)
}

func (l Language) catalog() catalog {
	if found, ok := catalogs[l]; ok {
		return found
	}
	return catalogs[English]
}

// A key missing from a translation falls back to English; one missing from English shows as itself.
func (l Language) message(key string) string {
	if message, ok := l.catalog().messages[key]; ok {
		return message
	}
	if message, ok := english[key]; ok {
		return message
	}
	return key
}
