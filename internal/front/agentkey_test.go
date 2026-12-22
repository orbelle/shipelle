package front

import (
	"crypto/sha256"
	"strings"
	"testing"
)

const testAgentKey = "6d1f0c2b9a8e7d6c5b4a39281706f5e4d3c2b1a09f8e7d6c5b4a392817060504"

func TestAgentKeyIsHashedAndConstantTime(t *testing.T) {
	k := NewAgentKey(testAgentKey)
	if !k.On() || !k.Admits("Bearer "+testAgentKey) {
		t.Fatal("the key is not admitted")
	}
	if k.digest != sha256.Sum256([]byte(testAgentKey)) {
		t.Fatal("the key is not kept as its SHA-256 digest")
	}
	for _, h := range []string{
		"Bearer " + testAgentKey[:40],
		"Bearer " + testAgentKey + "0",
		"Bearer " + strings.ToUpper(testAgentKey),
		"Basic " + testAgentKey,
		"bearer " + testAgentKey,
		"Bearer ",
		testAgentKey,
		"",
		"Bearer " + deployTokenPrefix + testAgentKey,
	} {
		if k.Admits(h) {
			t.Errorf("admitted %q", h)
		}
	}
	if NewAgentKey(deployTokenPrefix + testAgentKey).Admits("Bearer " + deployTokenPrefix + testAgentKey) {
		t.Error("a deploy token was admitted as the agent key")
	}
	if (AgentKey{}).Admits("Bearer " + testAgentKey) {
		t.Error("an unset key admitted a request")
	}
}
