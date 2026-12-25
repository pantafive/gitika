package desktop

import (
	"bytes"
	_ "embed"
	"html/template"

	"github.com/pantafive/gitika/i18n"
)

//go:embed signin_page.html
var signInPageSource string

var signInPageTemplate = template.Must(template.New("sign-in").Parse(signInPageSource))

// SignInPage is what the browser ends on once GitLab has answered, err being why a sign-in failed. The account is read
// and saved after that, so the page promises no more than the way back.
func SignInPage(err error) []byte {
	language, outcome := i18n.Resolve(""), "done"
	if err != nil {
		outcome = "failed"
	}
	var page bytes.Buffer
	if signInPageTemplate.Execute(&page, map[string]string{
		"Language": string(language), "Title": language.T("sign_in." + outcome), "Hint": language.T("sign_in." + outcome + ".hint"),
	}) != nil {
		return nil
	}
	return page.Bytes()
}
