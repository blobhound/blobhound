package api

import "testing"

func TestRequestMessage(t *testing.T) {
	got := RequestMessage("https://example.org", "GET", "/v2/objects?limit=1&after=", "123", "nonce", nil)
	want := "https://example.org\nGET\n/v2/objects?limit=1&after=\n123\nnonce\n" +
		"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	if string(got) != want {
		t.Fatalf("unexpected request framing: %q", got)
	}
}
