package server

import "testing"

func TestTheDataPlaneSettingServesTheEnvsRegistryOnly(t *testing.T) {
	t.Parallel()
	r := Registry{Server: "exampleregistry.azurecr.io", DataURL: "http://registry.example/acr"}
	for server, want := range map[string]string{
		"exampleregistry.azurecr.io": "http://registry.example/acr",
		"otherregistry.azurecr.io":   "https://otherregistry.azurecr.io",
	} {
		if got := r.URLOf(server); got != want {
			t.Errorf("%s: %s", server, got)
		}
	}
}
