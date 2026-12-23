package desktop_test

import (
	"encoding/json"

	"github.com/pantafive/gitika/rules"
)

func ruleJSON(list []rules.Rule) string {
	data, err := json.Marshal(list)
	if err != nil {
		panic(err)
	}
	return string(data)
}
