package rulesfile_test

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/rulesfile"
)

// People copy the README's rules file, so each of its rules must decide what its name says.
func TestREADMEExampleDecidesWhatItsRulesSay(t *testing.T) {
	readme, err := os.ReadFile("../README.md")
	require.NoError(t, err)
	_, example, found := strings.Cut(string(readme), "```yaml\n")
	require.True(t, found)
	example, _, found = strings.Cut(example, "```")
	require.True(t, found)
	list, err := rulesfile.Parse([]byte(example))
	require.NoError(t, err)
	filter, err := rules.NewFilter(list, nil)
	require.NoError(t, err)

	run := func(branch string) inbox.Notification {
		return inbox.Notification{Subject: inbox.SubjectCI, Title: "CI workflow run failed for " + branch + " branch"}
	}
	for _, branch := range []string{"feat/launch", "fix-fuel-gauge"} {
		assert.Equal(t, "CI on feature branches", filter.Decide(run(branch)).Rule, branch)
	}
	assert.Empty(t, filter.Decide(run("main")).Rule)
	forAgents := func(kind inbox.Kind) rules.Verdict {
		return filter.DecideFor(inbox.Notification{Subject: inbox.SubjectPullRequest, Kind: kind}, rules.AudienceAgents)
	}
	assert.Equal(t, "Agents skip passed checks", forAgents(inbox.KindChecksPassed).Rule)
	assert.Empty(t, forAgents(inbox.KindCheckFailed).Rule)
}
