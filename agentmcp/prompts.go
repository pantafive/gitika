package agentmcp

import "encoding/json"

const promptWatch = "watch"

const watchPromptText = `Subscribe this session to the GitHub or GitLab activity its task depends on.
1. Run ` + "`gh pr view --json url,closingIssuesReferences`" + ` in the repository to find the pull request of the current branch and the issues it closes. In a GitLab repository run ` + "`glab mr view --output json`" + ` instead: web_url is the merge request, and the answer to the watch call names the issues it closes. If the branch has no pull request, say so and stop; do not create one.
2. Choose the issues that matter for this task: those the pull request closes and any issue the task is explicitly about. Leave out issues that are only loosely related.
3. Call the gitika watch tool once with the pull request URL and the chosen issue URLs.
4. Reply with one line naming what is now watched.`

var promptDefinitions = []map[string]any{
	{
		"name":        promptWatch,
		"title":       "Watch this branch's pull request",
		"description": "Find the pull request of the current branch and its linked issues, then watch them.",
	},
}

func (s *server) getPrompt(msg incoming) {
	var params struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(msg.Params, &params); err != nil || params.Name != promptWatch {
		s.out.fail(msg.ID, codeInvalidParams, "unknown prompt: "+params.Name)
		return
	}
	s.out.reply(msg.ID, map[string]any{
		"description": promptDefinitions[0]["description"],
		"messages": []map[string]any{{
			"role":    "user",
			"content": map[string]any{"type": "text", "text": watchPromptText},
		}},
	})
}
