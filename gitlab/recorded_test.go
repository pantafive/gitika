package gitlab_test

import (
	_ "embed"
	"encoding/json"
	"strings"
)

// recordedAnswers are parts of what GitLab CE 19.7.0 answered to the requests of this package.
//
//go:embed testdata/recorded.json
var recordedAnswers []byte

// changes are values by their path, such as "author.username".
type changes map[string]any

// recorded is a recorded answer with some of its values changed. It panics on a value GitLab did not send, so that no
// example can claim a field GitLab does not have.
func recorded(path string, with changes) string {
	var answers any
	if err := json.Unmarshal(recordedAnswers, &answers); err != nil {
		panic(err)
	}
	parent, last := holderOf(answers, path)
	answer := parent[last]
	for field, value := range with {
		holder, key := holderOf(answer, field)
		holder[key] = value
	}
	changed, err := json.Marshal(answer)
	if err != nil {
		panic(err)
	}
	return string(changed)
}

func holderOf(value any, path string) (map[string]any, string) {
	keys := strings.Split(path, ".")
	for i, key := range keys {
		holder, _ := value.(map[string]any)
		next, ok := holder[key]
		if !ok {
			panic("GitLab sent no " + path)
		}
		if i == len(keys)-1 {
			return holder, key
		}
		value = next
	}
	panic("no path")
}

func list(elements ...string) json.RawMessage {
	return json.RawMessage("[" + strings.Join(elements, ",") + "]")
}
