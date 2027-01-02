package install

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const signInDesign = "docs/design-sign-in.md"

func signInSection(t *testing.T, heading string) string {
	t.Helper()
	_, section, ok := strings.Cut(repoFile(t, signInDesign), "\n## "+heading+"\n")
	if !ok {
		t.Fatalf("%s has no section %q", signInDesign, heading)
	}
	section, _, _ = strings.Cut(section, "\n## ")
	return section
}

func signInPart(t *testing.T, heading, part string) string {
	t.Helper()
	_, text, ok := strings.Cut(signInSection(t, heading), "\n### "+part+"\n")
	if !ok {
		t.Fatalf("%q of %s has no part %q", heading, signInDesign, part)
	}
	text, _, _ = strings.Cut(text, "\n### ")
	return text
}

func needReasons(t *testing.T, section string) {
	t.Helper()
	_, table, ok := strings.Cut(section, "\n| Choice | Reason |\n")
	if !ok {
		t.Fatal("no table of choices with their reasons")
	}
	table, _, _ = strings.Cut(table, "\n\n")
	rows := strings.Split(table, "\n")[1:]
	if len(rows) == 0 {
		t.Error("no choice has a reason")
	}
}

func TestTheSignInDesignSaysThatNothingIsBuiltAndNamesFilesThatExist(t *testing.T) {
	doc := repoFile(t, signInDesign)
	top, _, _ := strings.Cut(doc, "\n## ")
	if !strings.Contains(top, "**Nothing in this document is built.**") {
		t.Error("the top does not say that nothing is built")
	}
	needLines(t, signInSection(t, "How it works today"), map[string][]string{
		"| Settings |":        {"`internal/server/clerksettings.go`"},
		"| Check of a call |": {"`client_id` or `azp`", "`email_verified`", "`act`", "`internal/server/auth.go`"},
		"| Sign-out |":        {"revoked"},
	})
	files := regexp.MustCompile("`((?:internal|tests)/[a-z0-9_/]+(?:\\.[a-z]+)?)`").FindAllStringSubmatch(doc, -1)
	if len(files) < 10 {
		t.Fatalf("found only %d files", len(files))
	}
	for _, m := range files {
		if _, err := os.Stat(filepath.Join("..", "..", m[1])); err != nil {
			t.Error(err)
		}
	}
}

func TestTheSignInDesignFillsEveryCell(t *testing.T) {
	cells := 0
	for _, line := range strings.Split(repoFile(t, signInDesign), "\n") {
		if !strings.HasPrefix(line, "|") {
			cells = 0
			continue
		}
		row := strings.Split(strings.Trim(line, "|"), "|")
		for i := range row {
			row[i] = strings.TrimSpace(row[i])
		}
		if cells == 0 {
			cells = len(row)
		}
		if len(row) != cells || slices.Contains(row, "") {
			t.Errorf("not %d filled cells in %q", cells, line)
		}
	}
}

func TestTheSignInDesignLinksOnlyToItsOwnHeadings(t *testing.T) {
	doc := repoFile(t, signInDesign)
	anchors := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^#{2,3} (.+)$`).FindAllStringSubmatch(doc, -1) {
		plain := regexp.MustCompile(`[^a-z0-9 -]`).ReplaceAllString(strings.ToLower(m[1]), "")
		anchors[strings.ReplaceAll(plain, " ", "-")] = true
	}
	for _, m := range regexp.MustCompile(`\]\(#([^)]+)\)`).FindAllStringSubmatch(doc, -1) {
		if !anchors[m[1]] {
			t.Errorf("no heading for #%s", m[1])
		}
	}
}

func TestTheSignInDesignListsWhatAProviderMustOffer(t *testing.T) {
	section := signInSection(t, "What a provider must offer")
	needLines(t, section, map[string][]string{
		"| Needed |":                                  {"How to check it", "Why"},
		"| Metadata whose `issuer`":                   {"exactly"},
		"| Access tokens that are JWTs":               {"RS256"},
		"| An id of the person":                       {"never changes"},
		"| A refresh token":                           {"`offline_access`"},
		"| Impersonation":                             {"`act`"},
		"**The choice: an access token":               {"never an ID token"},
		"A provider that lacks one of these":          {"cannot be used"},
		"**Also not chosen: the server signs tokens ": {"as fly.io does"},
	})
	needLines(t, signInPart(t, "What a provider must offer", "When a part is missing that is not essential"), map[string][]string{
		"| Missing |":                       {"What shipelle does", "Why"},
		"| `device_authorization_endpoint`": {"`shipelle login --browser`"},
		"| `revocation_endpoint`":           {"`shipelle logout`", "exits 0"},
		"| `email_verified`":                {"named by id"},
		"| `act`":                           {"impersonation cannot happen"},
	})
}

func TestTheSignInDesignKeepsTheClerkNames(t *testing.T) {
	section := signInSection(t, "The names of settings and secrets")
	needLines(t, section, map[string][]string{
		"| `SHIPELLE_SERVER_LOGIN_ISSUER` |":              {"`SHIPELLE_SERVER_CLERK_ISSUER`", "`clerk-issuer`"},
		"| `SHIPELLE_SERVER_LOGIN_CLI_CLIENT_ID` |":       {"`SHIPELLE_SERVER_CLERK_CLI_CLIENT_ID`", "`clerk-cli-client-id`"},
		"| `SHIPELLE_SERVER_LOGIN_DASHBOARD_CLIENT_ID` |": {"`SHIPELLE_SERVER_CLERK_DASHBOARD_CLIENT_ID`", "`clerk-dashboard-client-id`"},
		"| `SHIPELLE_SERVER_LOGIN_SECRET_NAME` |":         {"`SHIPELLE_SERVER_CLERK_SECRET_NAME`", "`login-client-secret`", "`clerk-client-secret`"},
		"| `SHIPELLE_LOGIN_ISSUER`":                       {"`SHIPELLE_CLERK_ISSUER`", "`SHIPELLE_CLERK_CLIENT_ID`"},
		"| **The two groups are never mixed.**":           {"ignores the Clerk one"},
		"| With only the Clerk names":                     {"everything is as today", "changes nothing", "stays on Clerk"},
		"| `clerk`, `accounts`":                           {"stay reserved"},
	})
	needReasons(t, section)
	read := repoFile(t, "internal/server/config.go") + repoFile(t, "internal/cli/login.go")
	for _, m := range regexp.MustCompile(`"(SHIPELLE_(?:SERVER_)?CLERK_[A-Z_]+)"`).FindAllStringSubmatch(read, -1) {
		if !strings.Contains(section, "`"+m[1]+"`") {
			t.Errorf("no general name for %s", m[1])
		}
	}
}

func TestTheSignInDesignSaysWhoAPersonIs(t *testing.T) {
	who := "Who a person is"
	address := signInPart(t, who, "How the server knows that an address belongs to the person")
	needLines(t, address, map[string][]string{
		"| The provider vouches |":        {"`email_verified`", "`true`"},
		"| The operator vouches |":        {"id in the list"},
		"| `ann@example.com#<id>=admin`":  {"always match"},
		"- Someone with a valid sign-in":  {"from the provider's directory"},
		"- `SHIPELLE_SERVER_LOGIN_ID_CLA": {"cannot be `email`"},
	})
	needReasons(t, address)
	needLines(t, signInPart(t, who, "What takes the place of the email domain rule"), map[string][]string{
		"| Named by id |":                 {"**The list takes the place of the domain.**"},
		"| Without a verified address":    {"Refused", "`SHIPELLE_SERVER_DEPLOYERS` is unset"},
		"**The reason:** a whole tenant ": {"guests"},
	})
	guests := signInPart(t, who, "Guests of a tenant")
	needLines(t, guests, map[string][]string{
		"| The server takes someone for a guest": {"`acct`", "`idp`"},
		"| **A guest gets in only":               {"`guest:`", "their id"},
		"| A guest may be":                       {"not an admin"},
	})
	needReasons(t, guests)
}

func TestTheSignInDesignEndsASignInInTime(t *testing.T) {
	ends := "How a sign-in ends in time"
	revoked := signInPart(t, ends, "A revoked sign-in")
	needLines(t, revoked, map[string][]string{
		"**The rule: the server takes an access token for 15 minutes": {"without a revocation endpoint", "`iat`"},
		"**Signing out without a revocation endpoint.**":              {"12 hours"},
	})
	needReasons(t, revoked)
	needLines(t, signInPart(t, ends, "Impersonated sessions"), map[string][]string{
		"| Provider |":                    {"Reason"},
		"| Marks them with `act` |":       {"refused from the first one"},
		"| Offers impersonation, and doe": {"**It cannot be used until"},
		"- `shipelle check login` says":   {"`impersonation: not stated`"},
	})
}

func TestTheSignInDesignHasOneProviderForEachEnvironment(t *testing.T) {
	one := "One provider for each environment"
	needReasons(t, signInSection(t, one))
	needLines(t, signInSection(t, one), map[string][]string{
		"| An environment has one provider.": {"no fallback"},
	})
	needLines(t, signInPart(t, one, "How named people keep their levels"), map[string][]string{
		"| Levels and limits |":   {"stay with the same address"},
		"| Entries without an id": {"still belongs to the same person"},
		"| The dashboard |":       {"Every session ends"},
		"| App tokens |":          {"go on"},
		"| A person's own setting": {
			"lost",
		},
		"**The reason** to keep levels by address": {"pipelines"},
	})
	if !strings.Contains(signInPart(t, one, "How an operator changes the provider"), "\n5. ") {
		t.Error("the steps of a change are missing")
	}
}

func TestTheSignInDesignSaysHowAnOperatorGetsBackIn(t *testing.T) {
	section := signInSection(t, "When the provider is misconfigured")
	needLines(t, section, map[string][]string{
		"**The way back in is Azure":          {"no password", "no switch that turns the check off"},
		"| A general setting is missing":      {"code 2", "**nobody is locked out**"},
		"| The provider does not answer":      {"The server starts"},
		"| The dashboard's client or its sec": {"The CLI works"},
		"| No second way to sign in |":        {"attacker"},
		"| The server makes the checks":       {"in its log"},
	})
	needReasons(t, section)
}

func TestTheSignInDesignSaysWhatTheCheckReports(t *testing.T) {
	section := signInSection(t, "What shipelle check login reports")
	needLines(t, section, map[string][]string{
		"| `discovery` |":   {"Exit 1"},
		"| `keys` |":        {"RS256"},
		"| `token` |":       {"`userinfo`", "`audience`"},
		"| `device` |":      {"`browser`"},
		"| `dashboard` |":   {"`invalid_grant`", "`unproved`"},
		"| `missing` |":     {"`revocation`"},
		"- **With `--json`": {"`ok`, `issuer`, `client`, `keys`, `dashboard` and `env`"},
	})
	needReasons(t, section)
	needLines(t, signInPart(t, "What shipelle check login reports", "How install.md is arranged"), map[string][]string{
		"| 5.1 Clerk |":            {"DNS records"},
		"| 5.2 Microsoft Entra |":  {"steps"},
		"| 5.3 Another provider |": {"trial sign-in"},
		"**The reason:**":          {"one part of section 5"},
	})
}

func TestTheSignInDesignWorksThroughEntra(t *testing.T) {
	section := signInSection(t, "Microsoft Entra, worked through")
	needLines(t, section, map[string][]string{
		"| Needed |":                       {"What Entra does", "What follows"},
		"| An access token that the serve": {"opaque", "https://learn.microsoft.com/"},
		"| The version of the token |":     {"`requestedAccessTokenVersion`"},
		"| `email_verified` |":             {"named by id"},
		"| A fixed id |":                   {"`oid`"},
		"| Guests |":                       {"`acct`", "`guest:`"},
		"| Device sign-in |":               {"`authorization_declined`"},
		"| Revocation |":                   {"no `revocation_endpoint`", "15 minutes"},
		"| Impersonation |":                {"Not verified"},
	})
	if !strings.Contains(signInPart(t, "Microsoft Entra, worked through", "The steps for an operator"), "\n6. ") {
		t.Error("the steps for an operator are missing")
	}
	open := signInSection(t, "Not verified")
	needLines(t, open, map[string][]string{
		"| Point |":          {"Why it matters", "Settled by"},
		"| That `iat` in an": {"Entra", "Story 7"},
		"| That `acct` and":  {"guest", "Story 7"},
	})
}

func TestTheSignInDesignNamesTheDifferencesFromFly(t *testing.T) {
	needLines(t, signInSection(t, "What fly.io has"), map[string][]string{
		"On fly.io a person has an account":  {"Google Workspace or GitHub", "https://fly.io/docs/security/sso/"},
		"| Fly.io | Shipelle | Why |":        {"Why"},
		"| Google Workspace or GitHub |":     {"Any OpenID Connect provider"},
		"| Two providers can be on at once ": {"One for each environment"},
		"| `fly auth login` opens":           {"`shipelle login`"},
	})
}

func TestTheSignInDesignEndsWithTheStoriesAndTheirTests(t *testing.T) {
	_, last, _ := strings.Cut(repoFile(t, signInDesign), "\n## The stories, in order\n")
	if last == "" || strings.Contains(last, "\n## ") {
		t.Fatal("the stories are not the last section")
	}
	needLines(t, last, map[string][]string{
		"Each can be released alone": {"Clerk names changes in none of them"},
		"| Story |":                  {"stand-in for the provider can prove"},
		"| 7 |":                      {"real tenant"},
	})
	stories := regexp.MustCompile(`(?m)^(\d+)\. \*\*`).FindAllStringSubmatch(last, -1)
	if len(stories) != 7 {
		t.Fatalf("%d stories, not 7", len(stories))
	}
	for _, s := range stories {
		if !strings.Contains(last, "\n| "+s[1]+" | ") {
			t.Errorf("story %s does not say what a stand-in can prove", s[1])
		}
	}
}
