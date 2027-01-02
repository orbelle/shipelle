package release

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func readDoc(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(path)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func versionSections(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, part := range strings.Split(readDoc(t, "docs/releases.md"), "\n## ")[1:] {
		version, body, _ := strings.Cut(part, "\n")
		if !regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(version) {
			t.Errorf("docs/releases.md: the heading %q is not a version", version)
		}
		if _, dup := out[version]; dup {
			t.Errorf("docs/releases.md has two sections %s", version)
		}
		out[version] = body
	}
	return out
}

func TestEachVersionSaysWhatChangedAndWhatGoingBackLoses(t *testing.T) {
	sections := versionSections(t)
	if len(sections) == 0 {
		t.Fatal("docs/releases.md has no version")
	}
	for version, body := range sections {
		for _, point := range []string{
			`(?m)^### Settings$`,
			`(?m)^- New: \S`,
			`(?m)^- Changed: \S`,
			`(?m)^- Removed: \S`,
			`(?m)^### Rights and resources\n\n[^#\s]`,
			`(?m)^### Going back( to v[0-9.]+)?\n\n[^#\s]`,
		} {
			if !regexp.MustCompile(point).MatchString(body) {
				t.Errorf("docs/releases.md: %s has nothing for %s", version, point)
			}
		}
	}
}

func TestV030SaysWhatChangedSinceV020(t *testing.T) {
	body := versionSections(t)["v0.3.0"]
	settings, back, ok := strings.Cut(body, "\n### Going back to v0.2.0\n")
	if !ok {
		t.Fatalf("v0.3.0 does not say what going back to v0.2.0 loses: %q", body)
	}
	for _, want := range []string{"- New: `SHIPELLE_SERVER_DEPLOYERS`", "Only an admin now reads or changes the secrets of the server itself"} {
		if !strings.Contains(settings, want) {
			t.Errorf("the settings of v0.3.0 lack %q", want)
		}
	}
	for _, want := range []string{"v0.2.0 ignores `SHIPELLE_SERVER_DEPLOYERS`", "everyone of the email domain who signs in may deploy"} {
		if !strings.Contains(back, want) {
			t.Errorf("going back to v0.2.0 lacks %q", want)
		}
	}
}

func TestTheNewestVersionIsFirst(t *testing.T) {
	var last []int
	for _, m := range regexp.MustCompile(`(?m)^## v([0-9]+)\.([0-9]+)\.([0-9]+)$`).FindAllStringSubmatch(readDoc(t, "docs/releases.md"), -1) {
		var version []int
		for _, part := range m[1:] {
			n, err := strconv.Atoi(part)
			if err != nil {
				t.Fatal(err)
			}
			version = append(version, n)
		}
		if last != nil && slices.Compare(version, last) >= 0 {
			t.Errorf("docs/releases.md: %s is below an older version", m[0])
		}
		last = version
	}
}

func TestV040SaysWhatChangedSinceV030(t *testing.T) {
	body := versionSections(t)["v0.4.0"]
	settings, rest, ok := strings.Cut(body, "\n### Rights and resources\n")
	if !ok {
		t.Fatalf("v0.4.0 does not say which rights and resources change: %q", body)
	}
	rights, back, ok := strings.Cut(rest, "\n### Going back to v0.3.0\n")
	if !ok {
		t.Fatalf("v0.4.0 does not say what going back to v0.3.0 loses: %q", body)
	}
	if strings.TrimSpace(rights) != "Nothing to add or change." {
		t.Errorf("the rights and resources of v0.4.0 are %q", rights)
	}
	for _, want := range []string{
		"`SHIPELLE_SERVER_DEPLOYERS` also takes `agent:<name>=<level>`",
		"the server's own secret `sign-in-<name>`",
		"It holds the credential of the agent `agent:<name>`",
		"counts without a restart",
		"An install without agents has nothing to change.",
		"`shipelle release` now sets the server's image to the tag and the digest that the registry gives for it",
		"When the registry gives no valid digest, nothing is released.",
	} {
		if !strings.Contains(settings, want) {
			t.Errorf("the settings of v0.4.0 lack %q", want)
		}
	}
	for _, want := range []string{
		"- First take every `agent:` entry off `SHIPELLE_SERVER_DEPLOYERS`: v0.3.0 does not start with one.",
		"Agents can no longer sign in.",
		"While `SHIPELLE_SERVER_DEPLOYERS` is set, the app tokens that an agent made are refused.",
		"While `SHIPELLE_SERVER_DEPLOYERS` is unset, the app tokens that an agent made work",
		"until they expire or are revoked",
		"`shipelle release` of v0.3.0 sets the tag without the digest.",
	} {
		if !strings.Contains(back, want) {
			t.Errorf("going back to v0.3.0 lacks %q", want)
		}
	}
	if !strings.HasPrefix(strings.TrimSpace(back), "- First take every `agent:` entry off") {
		t.Error("going back to v0.3.0 does not start with the agent entries")
	}
}

func TestV050SaysWhatChangedSinceV040(t *testing.T) {
	body := versionSections(t)["v0.5.0"]
	settings, rest, ok := strings.Cut(body, "\n### Rights and resources\n")
	if !ok {
		t.Fatalf("v0.5.0 does not say which rights and resources change: %q", body)
	}
	rights, back, ok := strings.Cut(rest, "\n### Going back to v0.4.0\n")
	if !ok {
		t.Fatalf("v0.5.0 does not say what going back to v0.4.0 loses: %q", body)
	}
	for _, part := range []struct {
		name, text string
		wants      []string
	}{
		{"the settings of v0.5.0", settings, []string{
			"- New: `SHIPELLE_SERVER_SANDBOX_GROUPS`, optional.",
			"- New: `SHIPELLE_SERVER_SANDBOX_URL`, optional.",
			"An install that sets neither behaves as before.",
			"This version only shows sandboxes: it creates, stops and removes none",
			"Azure offers the interface that shipelle reads them from as a preview",
			"tested against a stand-in for Azure, and not yet against a real sandbox group",
		}},
		{"the rights and resources of v0.5.0", rights, []string{
			"Only when you set `SHIPELLE_SERVER_SANDBOX_GROUPS`; otherwise there is nothing to add or change.",
			"the custom role Sandbox reader, with no actions and the one data action `Microsoft.App/sandboxGroups/sandboxes/read`",
			"on each group that the setting names",
			"The built-in role Container Apps SandboxGroup Data Owner works in its place, but it permits more than is needed",
		}},
		{"going back to v0.4.0", back, []string{
			"v0.4.0 ignores `SHIPELLE_SERVER_SANDBOX_GROUPS` and `SHIPELLE_SERVER_SANDBOX_URL`, and starts with them set.",
			"`shipelle apps` and the dashboard no longer show sandboxes.",
			"No app, secret or other data is lost.",
		}},
	} {
		for _, want := range part.wants {
			if !strings.Contains(part.text, want) {
				t.Errorf("%s: no %q", part.name, want)
			}
		}
	}
}

func TestV060SaysWhatChangedSinceV050(t *testing.T) {
	body := versionSections(t)["v0.6.0"]
	settings, rest, ok := strings.Cut(body, "\n### Rights and resources\n")
	if !ok {
		t.Fatalf("v0.6.0 does not say which rights and resources change: %q", body)
	}
	rights, back, ok := strings.Cut(rest, "\n### Going back to v0.5.0\n")
	if !ok {
		t.Fatalf("v0.6.0 does not say what going back to v0.5.0 loses: %q", body)
	}
	before, after, ok := strings.Cut(back, "\nWhat v0.5.0 does with what is left:\n")
	if !ok {
		t.Fatalf("v0.6.0 does not say what v0.5.0 does with what is left: %q", back)
	}
	for _, part := range []struct {
		name, text string
		wants      []string
	}{
		{"the settings of v0.6.0", settings, []string{
			"`deploy/app.toml` takes `type`, which is `container` or `sandbox`, and the table `[sandbox]`",
			"`SHIPELLE_SERVER_SANDBOX_GROUPS` now also gives the group that sandboxes are deployed to, which is the first one.",
			"`SHIPELLE_SERVER_REGISTRY_URL` is now also used to find the digest of an image",
			"An install without sandbox groups behaves as before, except for `shipelle release` when `SHIPELLE_SERVER_REGISTRY_URL` is set.",
			"Azure offers the interface that shipelle uses for sandboxes as a preview",
			"Deploying and operating a sandbox has been tested only against a stand-in for Azure, and not yet against a real sandbox group.",
			"Try it first in an environment that nobody depends on.",
			"It does not prove that the program in the sandbox works",
		}},
		{"the rights and resources of v0.6.0", rights, []string{
			"Only for those who deploy sandboxes; otherwise there is nothing to add or change.",
			"the custom role Sandbox deployer, with no actions and ten data actions.",
			"on the first group of `SHIPELLE_SERVER_SANDBOX_GROUPS` only, beside Sandbox reader",
			"the first group must carry the pull identity as a user-assigned identity",
			"Whoever may run commands in the group's sandboxes can read the secrets of the apps in them",
		}},
		{"what to do before going back to v0.5.0", before, []string{
			"Before you go back, while the server still runs v0.6.0:",
			"Run `shipelle destroy <app> --confirm <app>` for each app that runs as a sandbox.",
			"This also removes the app's own secrets and its registry repository",
			"Take `type` and `[sandbox]` out of each `deploy/app.toml`",
		}},
		{"what v0.5.0 does with what is left", after, []string{
			"An app that still runs as a sandbox keeps running",
			"`shipelle status`, `stop`, `start` and `exec` say that the app is not found",
			"Do not run `shipelle destroy` of v0.5.0 on such an app.",
			"v0.5.0 refuses a file that has `type` or `[sandbox]`",
			"The sandboxes that shipelle made, their snapshots and their disk images stay in the group",
		}},
	} {
		for _, want := range part.wants {
			if !strings.Contains(part.text, want) {
				t.Errorf("%s: no %q", part.name, want)
			}
		}
	}
	_, role, _ := strings.Cut(readDoc(t, "docs/install.md"), "```\nSandbox deployer\n")
	role, _, _ = strings.Cut(role, "```")
	want := strings.Fields(role)
	var got []string
	for _, m := range regexp.MustCompile("(?m)^  - `(Microsoft\\.App/\\S+)`$").FindAllStringSubmatch(rights, -1) {
		got = append(got, m[1])
	}
	if len(want) != 10 || !slices.Equal(got, want) {
		t.Errorf("v0.6.0 gives Sandbox deployer %q, docs/install.md %q", got, want)
	}
}

func TestV070SaysWhatChangedSinceV060(t *testing.T) {
	body := versionSections(t)["v0.7.0"]
	first, rest, ok := strings.Cut(body, "\n### Settings\n")
	if !ok {
		t.Fatalf("v0.7.0 does not say which settings change: %q", body)
	}
	settings, rest, ok := strings.Cut(rest, "\n### Rights and resources\n")
	if !ok {
		t.Fatalf("v0.7.0 does not say which rights and resources change: %q", body)
	}
	rights, back, ok := strings.Cut(rest, "\n### Going back to v0.6.0\n")
	if !ok {
		t.Fatalf("v0.7.0 does not say what going back to v0.6.0 loses: %q", body)
	}
	if !strings.HasPrefix(strings.TrimSpace(first), "After the server runs v0.7.0, it refuses each shipelle CLI of v0.6.0 or older with 403, until `shipelle update` or the install command was run on that machine.") {
		t.Errorf("v0.7.0 does not say first that older CLIs are refused: %q", first)
	}
	for _, part := range []struct {
		name, text string
		wants      []string
	}{
		{"the start of v0.7.0", first, []string{
			"This also holds for pipelines and scripts with an installed CLI.",
			"It also holds for programs that call `/v1` themselves",
			"They have to send the header `X-Shipelle-Client`",
			"A published service that asks for its attachments, with `GET /v1/data/attachments`, is not concerned.",
			"`curl -fsSL <server>/download/install.sh | bash -s -- --from <server>`",
		}},
		{"the settings of v0.7.0", settings, []string{
			"- New: no setting of the server.",
			"`shipelle images prune <app> --keep N` removes old images of an app",
			"With `--dry-run` it shows what it would remove, and removes nothing.",
			"the newest N images;",
			"every image that an app or job of the environment uses: in an active revision, in the revision that a failed deploy would go back to, or in a sandbox that shipelle deployed;",
			"every image that `--keep-image` names, by tag or digest;",
			"every image that is locked against deletion in the registry.",
			"Shipelle does not know which images run elsewhere",
			"has been tested only against stand-ins for Azure and the registry, and not yet against a real registry.",
		}},
		{"the rights and resources of v0.7.0", rights, []string{
			"Nothing to add or change. `shipelle images prune` needs no new right or setting:",
			"the role Registry token issuer on the registry",
			"in the registry that `SHIPELLE_SERVER_REGISTRY` names, a setting that the server already requires.",
			"with the role Sandbox deployer, which they already need",
			"the level `deployer` or `admin` where `SHIPELLE_SERVER_DEPLOYERS` is set",
			"An app's deploy token is refused",
		}},
		{"going back to v0.6.0", back, []string{
			"v0.6.0 takes calls without the header again",
			"A CLI of v0.7.0 keeps working with v0.6.0, with two differences.",
			"`shipelle images prune` says that it needs a newer server, and removes nothing.",
			"`shipelle apps` lists every sandbox as one that shipelle did not deploy",
			"Images that `shipelle images prune` removed do not come back.",
		}},
	} {
		for _, want := range part.wants {
			if !strings.Contains(part.text, want) {
				t.Errorf("%s: no %q", part.name, want)
			}
		}
	}
}

func TestV080SaysWhatChangedSinceV070(t *testing.T) {
	body := versionSections(t)["v0.8.0"]
	settings, rest, ok := strings.Cut(body, "\n### Rights and resources\n")
	if !ok {
		t.Fatalf("v0.8.0 does not say which rights and resources change: %q", body)
	}
	rights, back, ok := strings.Cut(rest, "\n### Going back to v0.7.0\n")
	if !ok {
		t.Fatalf("v0.8.0 does not say what going back to v0.7.0 loses: %q", body)
	}
	for name, wants := range map[string][]string{
		"SHIPELLE_SERVER_SANDBOX_MAX_COUNT":  {"It limits the number of sandboxes in the first group of `SHIPELLE_SERVER_SANDBOX_GROUPS`", "When it is unset, the number has no limit."},
		"SHIPELLE_SERVER_SANDBOX_MAX_CPU":    {"It limits the cpu of one sandbox, in cores", "When it is unset, only Azure's own limit holds."},
		"SHIPELLE_SERVER_SANDBOX_MAX_MEMORY": {"It limits the memory of one sandbox, in Gi", "When it is unset, only Azure's own limit holds."},
	} {
		line := regexp.MustCompile("(?m)^- New: `" + name + "`, optional\\..*$").FindString(settings)
		for _, want := range append(wants, "The server does not start with a value that is not valid.") {
			if !strings.Contains(line, want) {
				t.Errorf("v0.8.0 does not say of %s: %q", name, want)
			}
		}
		if !strings.Contains(back, "`"+name+"`") {
			t.Errorf("going back to v0.7.0 does not name %s", name)
		}
	}
	for _, part := range []struct {
		name, text string
		wants      []string
	}{
		{"the settings of v0.8.0", settings, []string{
			"The limits hold only for what shipelle deploys.",
			"Every sandbox in the first group counts towards the number, also one that is stopped or suspended, and one that shipelle did not make.",
			"The deploy of an app that already runs as a sandbox is not refused for the number.",
			"for that time the group may have more sandboxes than the number",
			"They are not a limit on money",
			"- Changed: `shipelle destroy <app>` says `app <app> not found in env <env>` for an app that is gone and left nothing to remove, also when Azure answers the delete with 204.",
			"It then ends with exit code 1 and prints nothing on standard output, also with `--json`, and `DELETE /v1/apps/<app>` answers 404.",
			"With 204, `shipelle destroy` ended with exit code 0, and its JSON had `\"destroyed\": true` and `\"state\": \"done\"`.",
			"the destroy removes it and says `destroyed` with exit code 0, as before.",
			"When the push scope map of a gone app cannot be removed, the answer is now always an error that says so, with 502.",
		}},
		{"the rights and resources of v0.8.0", rights, []string{
			"Nothing to add or change.",
		}},
		{"going back to v0.7.0", back, []string{
			"- v0.7.0 ignores `SHIPELLE_SERVER_SANDBOX_MAX_COUNT`",
			"and starts with them set.",
			"No limit holds there",
			"`shipelle destroy` of an app that is gone says again that it is destroyed, with exit code 0, when Azure answers 204.",
			"Nothing else changes.",
		}},
	} {
		for _, want := range part.wants {
			if !strings.Contains(part.text, want) {
				t.Errorf("%s: no %q", part.name, want)
			}
		}
	}
}

func TestV081SaysWhatChangedSinceV080(t *testing.T) {
	body := versionSections(t)["v0.8.1"]
	first, rest, ok := strings.Cut(body, "\n### Settings\n")
	if !ok {
		t.Fatalf("v0.8.1 does not say which settings change: %q", body)
	}
	settings, rest, ok := strings.Cut(rest, "\n### Rights and resources\n")
	if !ok {
		t.Fatalf("v0.8.1 does not say which rights and resources change: %q", body)
	}
	rights, back, ok := strings.Cut(rest, "\n### Going back to v0.8.0\n")
	if !ok {
		t.Fatalf("v0.8.1 does not say what going back to v0.8.0 loses: %q", body)
	}
	if strings.TrimSpace(rights) != "Nothing to add or change." {
		t.Errorf("the rights and resources of v0.8.1 are %q", rights)
	}
	for _, part := range []struct {
		name, text string
		wants      []string
	}{
		{"the start of v0.8.1", first, []string{
			"The deploy of a sandbox with a large image now works when Azure takes longer than 30 seconds to answer the request for its disk image.",
		}},
		{"the settings of v0.8.1", settings, []string{
			"- New: no setting.\n",
			"- Changed: no setting. ",
			"- Removed: no setting.\n",
			"`shipelle deploy` of a sandbox failed when Azure held the request that builds the disk image open for more than 30 seconds",
			"`building its disk image: Post \"<address>\": context deadline exceeded (Client.Timeout exceeded while awaiting headers)`",
			"The request that creates the sandbox had the same limit, and its error began with `creating it:`.",
			"Now the deploy waits for both up to `--timeout`, which is 10 minutes unless you give another.",
			"When Azure still makes the disk image or the sandbox after the deploy failed, the server now removes it.",
			"The new log line `app.deploy.late` says so.",
			"The server alone has to be updated for this. A CLI of v0.7.0 or v0.8.0 works with it as it is.",
			"In the CLI of v0.8.1 only the text of `shipelle help deploy` is new.",
			"This has been tested only against a stand-in for Azure, and not yet against a real sandbox group.",
		}},
		{"going back to v0.8.0", back, []string{
			"- The deploy of a sandbox with a large image fails there again",
			"- What Azure still makes after a deploy failed is not removed at once there",
			"- Nothing else changes.",
		}},
	} {
		for _, want := range part.wants {
			if !strings.Contains(part.text, want) {
				t.Errorf("%s: no %q", part.name, want)
			}
		}
	}
}

func TestV090SaysWhatChangedSinceV081(t *testing.T) {
	body := versionSections(t)["v0.9.0"]
	settings, rest, ok := strings.Cut(body, "\n### Rights and resources\n")
	if !ok {
		t.Fatalf("v0.9.0 does not say which rights and resources change: %q", body)
	}
	rights, back, ok := strings.Cut(rest, "\n### Going back to v0.8.1\n")
	if !ok {
		t.Fatalf("v0.9.0 does not say what going back to v0.8.1 loses: %q", body)
	}
	for _, part := range []struct {
		name, text string
		wants      []string
	}{
		{"the settings of v0.9.0", settings, []string{
			"- New: no setting. ",
			"- Changed: no setting. ",
			"- Removed: no setting.\n",
			"The deploy of a sandbox with `suspend_after` failed before, because the request to Azure left out the mode of the suspend",
			"The mode is now sent",
			"Its memory is kept, and its program goes on from there when it is started again, with `shipelle start <app>`.",
			"Whether Azure also starts it by itself, such as for a request or for `shipelle exec`, is not known",
			"now shows the status, Azure's error code and the names of the refused fields",
			"The text that Azure gives beside the code and the names, because it may repeat the value of a secret.",
			"A code or name that contains the value of a secret of the app, and in `shipelle deploy` also one that contains the value of a variable.",
			"A code or name of more than 128 characters, or with a character other than",
			"Every code and name, when the server cannot read the app's secrets",
			"still shows its text, as before, unless that contains such a value.",
			"`shipelle certs add <domain> -a <app>` makes a public or private app answer at `https://<domain>`, with a certificate that Azure makes and renews.",
			"While the DNS records of the domain are missing, it prints the ones to make, changes nothing in Azure and ends with exit code 1.",
			"`shipelle certs remove <domain> -a <app>` takes off the domain, the certificate that shipelle made and the sign-in address, and nothing else.",
			"`shipelle destroy` of an app also removes the certificates that shipelle made for its domains",
			"- `suspend_after`: the server alone.",
			"- The errors of a sandbox, and `shipelle destroy`: the server alone.",
			"- `shipelle certs`: the server and the CLI.",
			"All of this has been tested only against a stand-in for Azure, and not yet on the real one.",
		}},
		{"the rights and resources of v0.9.0", rights, []string{
			"Only for those who use `shipelle certs`; otherwise there is nothing to add or change.",
			"the custom role App certificates, with four actions and no data actions. Assign it to the server's identity on the Container Apps environment:",
			"The role is needed only for `shipelle certs`, and for `shipelle destroy` of an app that got a domain with it",
		}},
		{"going back to v0.8.1", back, []string{
			"It stays, and Azure still suspends it",
			"Its next deploy fails there while `deploy/app.toml` has `suspend_after`",
			"The sandbox that is there stays.",
			"Without `suspend_after` the deploy works, and the new sandbox is never suspended.",
			"The domain and its certificate stay on the app, also when v0.8.1 deploys it.",
			"When v0.8.1 makes a public app private, sign-in at the domain does not work until v0.9.0 deploys the app again.",
			"`shipelle certs` does not work there",
			"`shipelle destroy` of v0.8.1 leaves the certificate in the environment",
			"What is not known, because the code does not show it:",
		}},
	} {
		for _, want := range part.wants {
			if !strings.Contains(part.text, want) {
				t.Errorf("%s: no %q", part.name, want)
			}
		}
	}
	install := readDoc(t, "docs/install.md")
	_, role, _ := strings.Cut(install, "\nApp certificates\n")
	role, _, _ = strings.Cut(role, "```")
	want := strings.Fields(role)
	var got []string
	for _, m := range regexp.MustCompile("(?m)^  - `(Microsoft\\.App/\\S+)`$").FindAllStringSubmatch(rights, -1) {
		got = append(got, m[1])
	}
	if len(want) != 4 || !slices.Equal(got, want) {
		t.Errorf("v0.9.0 gives App certificates %q, docs/install.md %q", got, want)
	}
	if !strings.Contains(install, "| App certificates (custom, below) | The Container Apps environment |") {
		t.Error("docs/install.md gives App certificates another scope than v0.9.0")
	}
}

func TestV0100SaysWhatChangedSinceV090(t *testing.T) {
	body := versionSections(t)["v0.10.0"]
	first, rest, ok := strings.Cut(body, "\n### Settings\n")
	if !ok {
		t.Fatalf("v0.10.0 does not say which settings change: %q", body)
	}
	settings, rest, ok := strings.Cut(rest, "\n### Rights and resources\n")
	if !ok {
		t.Fatalf("v0.10.0 does not say which rights and resources change: %q", body)
	}
	rights, back, ok := strings.Cut(rest, "\n### Going back to v0.9.0\n")
	if !ok {
		t.Fatalf("v0.10.0 does not say what going back to v0.9.0 loses: %q", body)
	}
	if !strings.HasPrefix(strings.TrimSpace(first), "This version closes a fault. Update if anyone deploys sandboxes. With v0.8.1 and v0.9.0, whoever may deploy a sandbox could name the build of another app that is under way, and so run or remove it. Updating the server closes it") {
		t.Errorf("v0.10.0 does not say first that it closes a fault: %q", first)
	}
	between := func(text, from, to string) string {
		t.Helper()
		_, part, ok := strings.Cut(text, "\n"+from)
		if !ok {
			t.Errorf("v0.10.0 has no part %q", from)
		}
		part, _, ok = strings.Cut(part, "\n"+to)
		if !ok {
			t.Errorf("v0.10.0 has no part %q after %q", to, from)
		}
		return part
	}
	const (
		scaling   = "Scaling by requests, with `concurrency` in `[scale]` of `deploy/app.toml`:"
		schedules = "Commands on a schedule, with `[[schedules]]` in `deploy/app.toml`:"
		redis     = "Redis, with `shipelle redis attach -a <app>` and `shipelle redis detach -a <app>`:"
		load      = "The load of an app, on its page in the dashboard:"
		releases  = "The releases of an app, with `shipelle releases -a <app>`:"
		backups   = "The restore times of a database, with `shipelle db backup list <db>`:"
		update    = "What to update for each change:"
	)
	for _, part := range []struct {
		name, text string
		wants      []string
	}{
		{"the start of v0.10.0", first, []string{
			"v0.8.0 and older do not have the fault",
			"`revision must begin with <app>--`",
		}},
		{"the settings of v0.10.0", settings, []string{
			"- New: `SHIPELLE_SERVER_REDIS_URL`, optional.",
			"When it is unset, `shipelle redis` is refused and names this setting.",
			"- New: `SHIPELLE_SERVER_REDIS_PASSWORD_NAME`, optional.",
			"When it is unset, the name is `redis-password`.",
			"- Changed: no setting. ",
			"- Removed: no setting.\n",
			"All of this has been tested only against a stand-in for Azure, and not yet on the real one.",
			"the users that `shipelle redis` makes were also tested on a real Redis 7, Redis 8 and Valkey 8",
		}},
		{"scaling by requests", between(settings, scaling, schedules), []string{
			"It needs no setting of the server.", "Default: none. An app without it notices nothing",
		}},
		{"commands on a schedule", between(settings, schedules, redis), []string{
			"It needs no setting of the server", "`shipelle runs <app>`", "10 by default, and up to 50 with `--limit`",
			"Default: none. An app without it notices nothing", "The server does read the list of jobs whenever it deploys, changes or destroys an app.",
		}},
		{"Redis", between(settings, redis, load), []string{
			"`REDIS_URL` and `REDIS_KEY_PREFIX`", "Default: no app is attached. An app that is not attached notices nothing", "`its Redis credential may still work`",
		}},
		{"the load of an app", between(settings, load, releases), []string{
			"no command, no key and no setting", "`The metrics are missing`", "The app itself notices nothing",
		}},
		{"the releases of an app", between(settings, releases, backups), []string{
			"It needs no setting.", "The list begins with the first deploy by v0.10.0", "The app notices nothing.",
		}},
		{"the restore times of a database", between(settings, backups, update), []string{
			"It needs no setting.", "It only reads.", "notices nothing",
		}},
		{"what to update for v0.10.0", between(settings, update, "All of this has been tested"), []string{
			"- The fault in the deploy of a sandbox: the server alone.",
			"- The load of an app: the server alone.",
			"- `concurrency`: the server and the CLI.",
			"- `[[schedules]]` and `shipelle runs`: the server and the CLI.",
			"- `shipelle redis`, `shipelle releases` and `shipelle db backup list`: the server and the CLI.",
			"the list of releases: the server alone.",
		}},
		{"the rights and resources of v0.10.0", rights, []string{
			"- New: the custom role Scheduled jobs, with four actions and no data actions. Assign it to the server's identity on the resource group:",
			"The role is needed only for `[[schedules]]`",
			"`app <app> is deployed as revision <revision>, but its schedules are not in line with deploy/app.toml`",
			"`schedule <name> is not set up: no access to`",
			"For the load of an app, the resource provider `Microsoft.Insights` must be registered on the subscription.",
			"`The metrics are missing: Azure did not give them.`",
			"`ACL SETUSER`, `ACL DELUSER` and `ACL SAVE`",
			"`the Redis of this environment has no ACL file`",
			"`the vault holds no password for the Redis`",
			"- `concurrency`, `shipelle releases`, `shipelle runs` and `shipelle db backup list` need no new right.",
		}},
		{"going back to v0.9.0", back, []string{
			"The fault in the deploy of a sandbox is open again there.",
			"What is not known, because the code does not show it: whether Azure keeps the rule `shipelle-requests` when a deploy does not name it",
		}},
		{"going back with a schedule", between(back, "An app that has a schedule:", "An app that has a request limit:"), []string{
			"Its jobs stay in Azure and keep running their commands at their times.",
			"Its next deploy is refused there with 400 while `deploy/app.toml` has `[[schedules]]`",
			"`shipelle destroy` there leaves the jobs, their identities and their roles on databases",
			"take `[[schedules]]` out of the file and deploy the app before you go back",
		}},
		{"going back with a request limit", between(back, "An app that has a request limit:", "An app that has an attached Redis:"), []string{
			"the rule `shipelle-requests` stays on it in Azure",
			"Its next deploy is refused there with 400 while `deploy/app.toml` has `concurrency`",
			"Whether Azure keeps the rule is not known",
		}},
		{"going back with an attached Redis", between(back, "An app that has an attached Redis:", "The rest:"), []string{
			"Its user stays in the Redis, and `REDIS_URL` and `REDIS_KEY_PREFIX` stay secrets of the app, also when v0.9.0 deploys it.",
			"but not the user `shipelle-app-<app>`: whoever kept the password can still use it",
			"The keys stay in the Redis in each case.",
		}},
	} {
		for _, want := range part.wants {
			if !strings.Contains(part.text, want) {
				t.Errorf("%s: no %q", part.name, want)
			}
		}
	}
	install := readDoc(t, "docs/install.md")
	_, role, _ := strings.Cut(install, "\nScheduled jobs\n")
	role, _, _ = strings.Cut(role, "```")
	want := strings.Fields(role)
	var got []string
	for _, m := range regexp.MustCompile("(?m)^  - `(Microsoft\\.App/\\S+)`$").FindAllStringSubmatch(rights, -1) {
		got = append(got, m[1])
	}
	if len(want) != 4 || !slices.Equal(got, want) {
		t.Errorf("v0.10.0 gives Scheduled jobs %q, docs/install.md %q", got, want)
	}
	if !strings.Contains(install, "| Scheduled jobs (custom, below) | Resource group |") {
		t.Error("docs/install.md gives Scheduled jobs another scope than v0.10.0")
	}
}

func TestV0110SaysWhatChangedSinceV0100(t *testing.T) {
	body := versionSections(t)["v0.11.0"]
	settings, rest, ok := strings.Cut(body, "\n### Rights and resources\n")
	if !ok {
		t.Fatalf("v0.11.0 does not say which rights and resources change: %q", body)
	}
	rights, back, ok := strings.Cut(rest, "\n### Going back to v0.10.0\n")
	if !ok {
		t.Fatalf("v0.11.0 does not say what going back to v0.10.0 loses: %q", body)
	}
	if !strings.HasPrefix(strings.TrimSpace(rights), "Nothing to add or change.") {
		t.Errorf("the rights and resources of v0.11.0 are %q", rights)
	}
	between := func(text, from, to string) string {
		t.Helper()
		_, part, ok := strings.Cut(text, "\n"+from)
		if !ok {
			t.Errorf("v0.11.0 has no part %q", from)
		}
		part, _, ok = strings.Cut(part, "\n"+to)
		if !ok {
			t.Errorf("v0.11.0 has no part %q after %q", to, from)
		}
		return part
	}
	const (
		putBack  = "An earlier release that is put back, with `shipelle releases rollback <version> -a <app>`:"
		canary   = "Part of the traffic first, with `shipelle deploy --canary <percent>`:"
		everyApp = "One thing changes for every container app:"
		limit    = "An entry that names apps, in `SHIPELLE_SERVER_DEPLOYERS`:"
		may      = "What such a person or agent can do in this version, whatever the level:"
		refused  = "Everything else is still refused, also for the named apps:"
		beyond   = "What the limit does not reach:"
		landlock = "The note on landlock in a sandbox:"
		update   = "What to update for each change:"
		untried  = "What was not tried on a real Azure:"
	)
	for _, part := range []struct {
		name, text string
		wants      []string
	}{
		{"the settings of v0.11.0", settings, []string{
			"- New: no setting.\n", "- Changed: `SHIPELLE_SERVER_DEPLOYERS`.", "- Removed: no setting.\n",
		}},
		{"an earlier release that is put back", between(settings, putBack, canary), []string{
			"`--timeout`", "10 minutes by default",
			"It needs the level `deployer` or `admin` where `SHIPELLE_SERVER_DEPLOYERS` is set.", "everyone who signs in may run it, but no agent.",
			"An app's deploy token and its secrets token are refused, and so is an entry that names apps.",
			"or a newer deploy takes its place meanwhile", "When the old file declares a secret that is no longer set, the command is refused and nothing is changed.", "A release from when the app was of the other type is refused too.",
			"It works for a container app and for a sandbox. It is refused for the server's own app, for an app with the tag `Protected=true`, for one that Terraform manages and for one that shipelle did not make.",
			"Only a release that v0.11.0 deployed can be put back.",
			"The app gets its present secrets",
			"An app that does not use it notices nothing.", "`shipellesetting--release-configs-<app>`",
		}},
		{"part of the traffic first", between(settings, canary, everyApp), []string{
			"`shipelle deploy --tag <image tag> --canary 10 --canary-for 15m`", "from 1 to 99", "5 minutes by default",
			"`deployer` or `admin` where `SHIPELLE_SERVER_DEPLOYERS` is set", "everyone who signs in may run it, but no agent.",
			"An app's deploy token may run it for its own app. A secrets token is refused, and so is an entry that names apps.",
			"When it is stopped, the traffic stays shared until the next `shipelle deploy` without `--canary`.",
			"It is only for a container app. A sandbox is refused, because it has no traffic to share. The server's own app, an app with the tag `Protected=true`, one that Terraform manages and one that shipelle did not make are refused",
			"A deploy that changes `port` is refused with `--canary`, and so is `--no-wait`.",
			"the earlier release gets all traffic again and the exit code is 1", "the new one gets all traffic at once",
			"An app that is deployed without `--canary` notices nothing.",
		}},
		{"what changes for every container app", between(settings, everyApp, limit), []string{
			"now leaves the traffic as it is and names the newer one",
		}},
		{"an entry that names apps", between(settings, limit, may), []string{
			"**It is not finished. Do not use it to separate teams, and count on nothing beyond what is written here.**",
			"An entry with the level `reader` or `deployer` can name apps, for a person or an agent.",
			"behind a colon and joined with `+`: `bob@example.com=deployer:web+orders-api`", "`agent:deploy-bot=deployer:web`",
			"without patterns", "The list counts from the next start of the server",
			"An install without such an entry behaves as before",
			"The server does not start, and ends with code 2, when an `admin` is limited, when an entry names more than 100 apps, or when a name is empty, given twice, not an app name or that of the server's own app.",
		}},
		{"what a limited entry can do", between(settings, may, refused), []string{
			"`shipelle env`", "`shipelle check login`", "`shipelle settings`", "`shipelle apps`", "`shipelle status` and `shipelle logs`",
			"Of a container app that the entry does not name, the list has only the name, the type, the state and health, the number of replicas, whether it is protected, and the tags.", "Of such a sandbox, it has only the name, the type, the size, the state, when it was made, and the labels.",
			"A sandbox that shipelle did not deploy has its id and group in place of a name, and with `--json` its region.", "`--json` has all of it.",
			"See every app and sandbox in `shipelle apps`.", "Read the status and the logs of the named apps",
			"In the dashboard, a person sees every app and sandbox in the list too, and no more than that of those that the entry does not name. They also see the page, load and logs of the named apps", "A `deployer` can also change their own setting for agents, and nothing else.",
		}},
		{"what a limited entry is refused", between(settings, refused, beyond), []string{
			"Every change, such as `shipelle deploy`, `scale`, `restart`, `stop` and `destroy`, by command and in the dashboard.", "A limited `deployer` cannot deploy.",
			"`shipelle exec`, `shipelle runs`, `shipelle releases`, `shipelle tokens`, `shipelle test`", "secrets, databases, buckets, volumes, data sets, services and the registry sign-in by command, also only to read them",
			"The app tokens that the person or agent made, also those from before the limit.", "The refusal is a 403 that names the limit",
		}},
		{"what the limit does not reach", between(settings, beyond, landlock), []string{
			"The dashboard's agent key", "What was given before stays",
		}},
		{"the note on landlock", between(settings, landlock, update), []string{
			"Only the text is new.",
		}},
		{"what to update for v0.11.0", between(settings, update, untried), []string{
			"- `shipelle releases rollback` and `shipelle deploy --canary`: the server and the CLI.",
			"- An entry that names apps: the server alone.",
			"- The note on landlock: the CLI alone.",
		}},
		{"what was not tried", between(settings, untried, "Try each new feature first"), []string{
			"- `shipelle releases rollback`: tested only against a stand-in for Azure",
			"- `shipelle deploy --canary`: tested only against a stand-in for Azure",
			"- An entry that names apps: tested only against a stand-in for Azure",
			"- The note on landlock is the exception.",
		}},
		{"going back with an entry that names apps", between(back, "An entry that names apps:", "An app whose traffic is shared between two releases:"), []string{
			"v0.10.0 does not start with one. It ends with code 2", "so nobody gets more access by it", "Put the entry back after an update to v0.11.0 again, and not before.",
			"Before you go back, take the whole entry off the list",
			"Do not take off only the app names: `bob@example.com=deployer` reaches every app",
			"Do not unset `SHIPELLE_SERVER_DEPLOYERS` when such entries were the only ones",
		}},
		{"going back with shared traffic", between(back, "An app whose traffic is shared between two releases:", "An app with an earlier release that was put back:"), []string{
			"the traffic stays shared as it is", "A `shipelle deploy --canary` that is still under way when v0.10.0 takes over ends with exit code 1.",
			"v0.10.0 then gives all traffic to the newest healthy release from before the new one",
			"The next `shipelle deploy` there gives its release all traffic",
			"before you go back",
		}},
		{"the rest of going back to v0.10.0", back, []string{
			"the releases that v0.10.0 deployed are in the list and cannot be put back",
		}},
	} {
		for _, want := range part.wants {
			if !strings.Contains(part.text, want) {
				t.Errorf("%s: no %q", part.name, want)
			}
		}
	}
}

func TestV0120SaysWhatChangedSinceV0110(t *testing.T) {
	first, rest, ok := strings.Cut(versionSections(t)["v0.12.0"], "\n### Settings\n")
	if !ok {
		t.Fatal("v0.12.0 does not say which settings change")
	}
	settings, rest, ok := strings.Cut(rest, "\n### Rights and resources\n")
	if !ok {
		t.Fatal("v0.12.0 does not say which rights and resources change")
	}
	rights, back, ok := strings.Cut(rest, "\n### Going back to v0.11.0\n")
	if !ok {
		t.Fatal("v0.12.0 does not say what going back to v0.11.0 loses")
	}
	between := func(text, from, to string) string {
		t.Helper()
		_, part, ok := strings.Cut("\n"+text, "\n"+from)
		if !ok {
			t.Errorf("v0.12.0 has no part %q", from)
		}
		part, _, ok = strings.Cut(part, "\n"+to)
		if !ok {
			t.Errorf("v0.12.0 has no part %q after %q", to, from)
		}
		return part
	}
	const (
		secret   = "A stored secret that is missing or cannot be read, in a deploy:"
		remedy   = "When a deploy is refused for a secret:"
		limit    = "An entry that names apps, in `SHIPELLE_SERVER_DEPLOYERS`:"
		may      = "What such a person or agent can do now and could not in v0.11.0, only for the apps that the entry names:"
		refused  = "What is still refused, also for the named apps:"
		everyApp = "What changes for every container app while any entry names apps, whoever deploys it:"
		beyond   = "What the limit does not reach:"
		tags     = "The tags in the dashboard:"
		update   = "What to update for each change:"
		untried  = "What was not tried on a real Azure:"
		backTo   = "An entry that names apps:"
		before   = "Before you go back, while the server still runs v0.12.0, do this in order"
		pull     = "The identity that Azure pulls images with, which can read every image in the registry:"
		stored   = "A stored secret:"
		others   = "The rest:"
	)
	for _, part := range []struct {
		name, text string
		wants      []string
	}{
		{"the start of v0.12.0", first, []string{
			"A deploy no longer leaves out a stored secret without saying so",
			"The limit of such an entry is still not finished. **Do not use it to separate teams.**",
			"The entry gets its new rights as soon as the server runs v0.12.0", "change the level of the entry to `reader` first",
		}},
		{"the settings of v0.12.0", settings, []string{
			"- New: `SHIPELLE_SERVER_SHARED_IMAGES`, optional.", "- Changed: `SHIPELLE_SERVER_DEPLOYERS`.", "- Removed: no setting.\n",
		}},
		{"a stored secret", between(settings, secret, remedy), []string{
			"- v0.11.0 and earlier asked the Key Vault for the list of secrets", "The deploy succeeded and nothing said so.",
			"is read by its name, also when the Key Vault does not list it yet", "up to 20 seconds. After that the deploy is refused with its name",
			"A secret that was removed is left out", "- For a container app, ", "- For a sandbox, ",
			"`shipelle deploy` now names the secrets that the app was given", "- One case is left:",
			"now wait up to 60 seconds", "exits with code 1",
		}},
		{"a deploy that is refused for a secret", between(settings, remedy, limit), []string{
			"`declares secrets not set in env <env>`: run `shipelle secrets set <app> <name>`",
			"`secret <name> of <app> is stored in env <env>, but the Key Vault does not give it`: deploy again.", "remove it with `shipelle secrets unset`",
			"run the same command again before you deploy",
		}},
		{"an entry that names apps", between(settings, limit, may), []string{
			"**The limit is not finished. Do not use it to separate teams, and count on nothing beyond what is written here.**",
			"An install without such an entry deploys container apps as before", "Some ways past it stay open", "None of it has been tried on a real Azure.",
		}},
		{"what a limited entry can do", between(settings, may, refused), []string{
			"With the level `reader` or `deployer`: read the runs of schedules, the releases", "A `reader` changes nothing and reads no secret value.",
			"Create, scale, restart, stop, start and destroy the app", "Read, set and remove its secrets", "domains, volumes, buckets and Redis",
			"Deploy it as a container app or a sandbox, also with `--canary`", "`shipelle releases rollback`", "`shipelle exec`", "`shipelle auth docker`",
			"A token has the limit of the one who made it", "In the dashboard:",
			"see the databases that a named app is attached to with `shipelle db attach`, with their backups and users", "the whole register of services and data sets",
			"Open `shipelle db connect` to a database that it is attached to.", "when the entry names both the app and the service", "Detach it from a database, a service or a data set",
			"Run `shipelle proxy` as the app, to a service that the entry names too or that the app is attached to.",
		}},
		{"what a limited entry is refused", between(settings, refused, everyApp), []string{
			"`shipelle db create` and `shipelle db attach`, and to add, change or remove a user of a database", "Every database that no named app is attached to",
			"of a service that the entry does not name", "`shipelle proxy` as an app that the entry does not name", "A redirect of a service.", "The values of the global secrets", "Every app that the entry does not name",
			"an image that is neither of `apps/<app>` of that app nor a shared one", "an identity in `identities` that the app does not have yet",
			"can still use the identity that Azure pulls images with", "The refusal is a 403 that names the limit",
		}},
		{"what changes for every container app", between(settings, everyApp, beyond), []string{
			"The app runs its image by digest.", "can no longer use the identity that Azure pulls images with", "`pull identity kept from the code`",
		}},
		{"what the limit does not reach", between(settings, beyond, tags), []string{
			"The dashboard's agent key", "Each app gets every global secret.", "has no limit, whoever holds it", "for up to an hour",
			"A database is shared by all its users.", "its schedules get the old rights", "(install.md#a-database-and-an-app-that-is-made-again)",
		}},
		{"the tags in the dashboard", between(settings, tags, update), []string{"Only the look is new."}},
		{"what to update for v0.12.0", between(settings, update, untried), []string{
			"- A stored secret that is missing or cannot be read: the server alone.", "- An entry that names apps: the server alone.", "- The tags in the dashboard: the server alone.",
		}},
		{"what was not tried", between(settings, untried, "Try a deploy first"), []string{
			"- A stored secret that is missing or cannot be read: tested only against", "- An entry that names apps, with its deploys, `shipelle exec` and app tokens: tested only against",
			"- The databases, services, data sets and `shipelle proxy` of such an entry: tested only against", "- An app that is made again under its name:",
			"- The registry sign-in of such an entry, and `SHIPELLE_SERVER_SHARED_IMAGES`: tested only against", "- The identity that is kept from the code: tested only against",
			"- The newer version of Azure's interface for Container Apps, which every install now uses: tested only against", "- The tags in the dashboard need nothing of Azure.",
		}},
		{"the rights and resources of v0.12.0", rights, []string{
			"No role or resource to add or change.", "`2025-01-01`", "`2024-03-01`", "100 scope maps and 100 tokens",
		}},
		{"going back with an entry that names apps", between(back, backTo, before), []string{
			"v0.11.0 starts with it and keeps the limit.", "the app tokens that they made are refused",
			"Everything about databases, services, data sets and `shipelle proxy` is refused to them again", "stays attached and goes on reading it",
			"Do not take off only the app names: `bob@example.com=deployer` reaches every app", "Do not unset `SHIPELLE_SERVER_DEPLOYERS`",
		}},
		{"what to do before going back to v0.11.0", between(back, before, pull), []string{
			"1. Change each `deployer` that names apps to `reader`, with the same app names, and unset `SHIPELLE_SERVER_SHARED_IMAGES`.",
			"2. Delete the registry's tokens whose names begin with `shipellepush-`", "delete the registry's scope maps with names `shipelle-app-<app>-push`",
			"4. Have someone whose entry names no apps deploy an image that they trust",
		}},
		{"the pull identity after going back", between(back, pull, stored), []string{
			"v0.11.0 does not know that it is kept from the code.", "it is not known whether it stays", "take the code of every app as able to read every image again",
		}},
		{"a stored secret after going back", between(back, stored, others), []string{
			"v0.11.0 leaves out a secret again without saying so", "They do not prove that the app got them.",
		}},
		{"the rest of going back to v0.11.0", back, []string{
			"v0.11.0 ignores `SHIPELLE_SERVER_SHARED_IMAGES`", "`shipelle-limit-`", "The schedules of an app that is made again under its name get the old rights", "no app, sandbox, secret or other data is lost by going back",
		}},
	} {
		for _, want := range part.wants {
			if !strings.Contains(part.text, want) {
				t.Errorf("%s: no %q", part.name, want)
			}
		}
	}
}

func TestV0130SaysWhatChangedSinceV0120(t *testing.T) {
	first, rest, ok := strings.Cut(versionSections(t)["v0.13.0"], "\n### Settings\n")
	if !ok {
		t.Fatal("v0.13.0 does not say which settings change")
	}
	settings, rest, ok := strings.Cut(rest, "\n### Rights and resources\n")
	if !ok {
		t.Fatal("v0.13.0 does not say which rights and resources change")
	}
	rights, back, ok := strings.Cut(rest, "\n### Going back to v0.12.0\n")
	if !ok {
		t.Fatal("v0.13.0 does not say what going back to v0.12.0 loses")
	}
	if strings.Contains(readDoc(t, "docs/releases.md"), "\n### Not released yet\n") {
		t.Error("docs/releases.md still has a part Not released yet")
	}
	between := func(text, from, to string) string {
		t.Helper()
		_, part, ok := strings.Cut("\n"+text, "\n"+from)
		if !ok {
			t.Errorf("v0.13.0 has no part %q", from)
		}
		part, _, ok = strings.Cut(part, "\n"+to)
		if !ok {
			t.Errorf("v0.13.0 has no part %q after %q", to, from)
		}
		return part
	}
	const (
		limits    = "Limits on container apps:"
		remove    = "Delete a database, with `shipelle db delete <database>`:"
		again     = "An app that is made again under its name, and its database:"
		bucket    = "The key of a bucket is renewed by itself:"
		startStop = "A token that only starts and stops several named apps, with `shipelle tokens create <app> [<app>...] --scope start-stop`:"
		logs      = "A deploy token that reads the logs of its app, with `shipelle tokens create <app> --logs`:"
		fields    = "The tag and the digest of an image as fields of their own:"
		sources   = "The page Data sources in the dashboard:"
		exec      = "The request of `shipelle exec`:"
		guarded   = "Guarded environments:"
		entry     = "An entry that names apps, in `SHIPELLE_SERVER_DEPLOYERS`:"
		update    = "What to update for each change:"
		untried   = "What was not tried on a real Azure:"
		before    = "Before you go back, while the server still runs v0.13.0, have an admin do this in order:"
		tokens    = "Start-stop tokens:"
		readLogs  = "Deploy tokens that read logs:"
		keys      = "Keys of buckets:"
		proofKey  = "The key of the health proofs:"
		databases = "Databases:"
		others    = "The rest:"
	)
	for _, part := range []struct {
		name, text string
		wants      []string
	}{
		{"the start of v0.13.0", first, []string{
			"**Guarded environments are not finished. Set neither `SHIPELLE_SERVER_ENV_BEFORE` nor `SHIPELLE_SERVER_ENV_BEFORE_KEY` yet.**",
			"Nothing changes for an environment that sets neither.",
			"that names apps is not finished. Do not use it to separate teams.**",
			"**Read this before you update if `SHIPELLE_SERVER_DEPLOYERS` is unset.**",
		}},
		{"the settings of v0.13.0", settings, []string{
			"- New: `SHIPELLE_SERVER_APP_MAX_COUNT`, optional.", "- New: `SHIPELLE_SERVER_APP_MAX_CPU`, optional.",
			"- New: `SHIPELLE_SERVER_APP_MAX_MEMORY`, optional.", "- New: `SHIPELLE_SERVER_APP_MAX_REPLICAS`, optional.",
			"- New: `SHIPELLE_SERVER_ENV_BEFORE` and `SHIPELLE_SERVER_ENV_BEFORE_KEY`, for guarded environments. **Set neither yet**",
			"- Removed: no setting.\n",
		}},
		{"limits on container apps", between(settings, limits, remove), []string{
			"is refused with 409, and nothing is changed", "**Another deploy of it at the same size is refused**", "`appLimits` with `--json`",
		}},
		{"deleting a database", between(settings, remove, again), []string{
			"**Shipelle cannot bring it back.**", "`--confirm <database>`", "It needs the level `admin`.", "nothing forces it", "`rolesLeft`",
		}},
		{"an app that is made again", between(settings, again, bucket), []string{
			"Now `shipelle destroy` removes the role", "`shipelle db attach` replaces a role that an old app left", "now lose them with the next deploy of their app",
		}},
		{"the key of a bucket", between(settings, bucket, startStop), []string{
			"30 days or less left", "gets a new revision within minutes after the update", "ends 70 minutes after the new revision serves", "`keysValidUntil` and `renewal`",
			"An app that runs as a sandbox gets none at all.", "and after a renewal that failed, the server keeps the present key working past its end, a week at a time",
		}},
		{"a start-stop token", between(settings, startStop, logs), []string{
			"Everything else is refused with 403.", "no entry in `SHIPELLE_SERVER_DEPLOYERS`", "`appsOutside`", "`tokensNarrowed`",
		}},
		{"a deploy token that reads logs", between(settings, logs, fields), []string{
			"Without `--logs`, a deploy token is refused the logs, as before.", "So is every token that exists",
		}},
		{"tag and digest", between(settings, fields, sources), []string{"`tag` and `digest` beside `image`", "What `image` does not name is left out."}},
		{"the page Data sources", between(settings, sources, exec), []string{"Neither page changes anything", "It needs no setting"}},
		{"the request of exec", between(settings, exec, guarded), []string{"no longer names the default shell, `/bin/sh`"}},
		{"guarded environments", between(settings, guarded, entry), []string{
			"**They are not finished. Make no environment a guarded one yet, and set neither `SHIPELLE_SERVER_ENV_BEFORE` nor `SHIPELLE_SERVER_ENV_BEFORE_KEY`.**",
			"Nothing can approve a deploy yet", "**Nothing changes for an environment that sets neither.**",
			"`shipelle prove <app> <guarded environment>`", "`shipelle proof-key replace`", "`shipelle requests`",
		}},
		{"an entry that names apps", between(settings, entry, update), []string{
			"**The limit is not finished. Do not use it to separate teams, and count on nothing beyond what this version does.**",
			"One way past it is closed", "The other ways stay open", "It has run only against stand-ins so far",
		}},
		{"what to update for v0.13.0", between(settings, update, untried), []string{
			"- Limits on container apps: the server alone.", "- `shipelle db delete`: both.", "- An app that is made again under its name: the server alone.",
			"- The key of a bucket: the server alone.", "- A start-stop token: both", "- A deploy token that reads logs: both", "- `tag` and `digest`: both.",
			"- The page Data sources: the server alone.", "- The request of `shipelle exec`: the CLI alone.",
			"- `shipelle prove`, `shipelle proof-key` and `shipelle requests`: both.", "- An entry that names apps: the server alone",
		}},
		{"what was not tried", between(settings, untried, "Try a deploy"), []string{
			"- Limits on container apps: tested only against", "- `shipelle db delete`: tested only against", "- An app that is made again under its name: tested only against",
			"- The key of a bucket: tested only against", "- A start-stop token and a deploy token that reads logs: tested only against", "- `tag` and `digest`: tested only against",
			"- The page Data sources: tested only against", "- The request of `shipelle exec`: tested only against",
			"- Health proofs, requests and guarded environments: tested only against", "- The limit of an entry that names apps, and the script that tries it: tested only against",
		}},
		{"the rights and resources of v0.13.0", rights, []string{"No role or resource to add or change.", "`PING`"}},
		{"what to do before going back to v0.12.0", between(back, before, tokens), []string{
			"1. Start the apps that a start-stop token stopped", "revoke each of these tokens with `shipelle tokens revoke <app> <id>`",
			"2. Run `shipelle storage list`.", "3. Run `shipelle db users list <database>` for each database.", "run `shipelle db users remove <database> <app>`",
			"4. If `shipelle db delete` said that Postgres kept roles", "5. If the key of the health proofs may be known to someone, run `shipelle proof-key replace`.",
			"It is refused for a protected app and for a sandbox.", "6. If you have limits on container apps that must hold in the meantime",
			"When `SHIPELLE_SERVER_DEPLOYERS` is set, change each `deployer` in it to `reader`", "When it is unset, everyone who signs in may deploy. Set it",
			"**An `admin` can still deploy, and so can the deploy tokens that an admin made.**",
		}},
		{"start-stop tokens after going back", between(back, tokens, readLogs), []string{
			"v0.12.0 refuses to run anything with one", "v0.12.0 knows only the first app of such a token.", "would then work for an app that was made again under that name",
		}},
		{"tokens that read logs after going back", between(back, readLogs, limits), []string{
			"v0.12.0 refuses them the logs", "Nobody gets more access by it", "After an update again they read the logs again",
		}},
		{"limits after going back", between(back, limits, keys), []string{"v0.12.0 ignores the four settings and starts with them set.", "**Nothing is limited there**", "Step 6 leaves that only to an `admin`."}},
		{"keys of buckets after going back", between(back, keys, proofKey), []string{
			"A key that v0.13.0 made works with v0.12.0", "v0.12.0 renews no key.", "A key that v0.13.0 kept working past its end, a week at a time, can end within a week", "and of one whose renewal failed",
			"two keys work until the end of each",
		}},
		{"the key of the health proofs after going back", between(back, proofKey, guarded), []string{
			"`shipellesetting--proof-key`", "nobody gets to it through shipelle", "Proofs that were given stay valid until their 24 hours are over.",
		}},
		{"guarded environments after going back", between(back, guarded, databases), []string{
			"v0.12.0 ignores `SHIPELLE_SERVER_ENV_BEFORE` and `SHIPELLE_SERVER_ENV_BEFORE_KEY`", "takes every deploy at once, without a proof or a request",
		}},
		{"databases after going back", between(back, databases, others), []string{
			"`shipelle destroy` leaves the Postgres role of an app again", "(install.md#a-database-and-an-app-that-is-made-again)",
		}},
		{"the rest of going back to v0.12.0", back, []string{
			"`tag` and `digest` are gone from the JSON", "no app, sandbox, secret or other data is lost by going back",
		}},
	} {
		for _, want := range part.wants {
			if !strings.Contains(part.text, want) {
				t.Errorf("%s: no %q", part.name, want)
			}
		}
	}
}

func TestDocsSayHowFarBackIsSupported(t *testing.T) {
	for _, path := range []string{"docs/install.md", "docs/SPEC.md"} {
		doc := readDoc(t, path)
		if !regexp.MustCompile(`Going back one version is supported, unless the section of the newer version in \S+ says otherwise\.`).MatchString(doc) {
			t.Errorf("%s does not say that going back one version is supported", path)
		}
		if !strings.Contains(doc, "Going back further is not promised.") {
			t.Errorf("%s does not say that going back further is not promised", path)
		}
	}
}

func TestDocsSayReleasesAreOnMain(t *testing.T) {
	for _, path := range []string{"README.md", "docs/SPEC.md"} {
		doc := strings.ReplaceAll(readDoc(t, path), "`", "")
		if !strings.Contains(doc, "tag on the branch main, which releases are published from") {
			t.Errorf("%s does not say that a release tag is on the branch main", path)
		}
	}
}

func TestNoTrackedFileNamesTheRenamedBranch(t *testing.T) {
	list := exec.Command("git", "ls-files", "-z")
	list.Dir = filepath.Join("..", "..")
	out, err := list.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	names := strings.Split(strings.Trim(string(out), "\x00"), "\x00")
	if len(names) < 100 {
		t.Fatalf("git ls-files lists only %d files", len(names))
	}
	renamed := regexp.MustCompile(`(?i)\b(?:origin|heads)/fresh\b|\bfresh\W+branch|\bbranch(?:es)?\b[^.]*\bfresh\b`)
	for _, name := range names {
		for i, line := range strings.Split(readDoc(t, name), "\n") {
			if renamed.MatchString(line) {
				t.Errorf("%s:%d names the renamed branch: %s", name, i+1, strings.TrimSpace(line))
			}
		}
	}
}
