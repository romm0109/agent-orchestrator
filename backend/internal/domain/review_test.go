package domain

import "testing"

// Only a whole marker is AO's: a person's review that quotes the prefix is not.
func TestHasReviewRunMarkerNeedsTheWholeMarker(t *testing.T) {
	for body, want := range map[string]bool{
		"findings\n\n" + ReviewRunMarker("run-9"):       true,
		"why does AO write `<!-- ao-review-run:` here?": false,
		"no marker": false,
	} {
		if got := HasReviewRunMarker(body); got != want {
			t.Errorf("HasReviewRunMarker(%q) = %v, want %v", body, got, want)
		}
	}
}

func TestReviewerCapabilitiesRejectCommandsThatCouldRunMore(t *testing.T) {
	for _, command := range []string{"npm test", "go test ./...", "npm run test:unit -- --run"} {
		if err := (ReviewerCapabilities{Commands: []string{command}}).Validate(); err != nil {
			t.Errorf("Validate(%q) = %v, want it accepted", command, err)
		}
	}
	for _, command := range []string{
		"", " npm test", "npm test && rm -rf x", "npm test; ls", "npm *", "npm test $(id)", "npm test\nls",
		"git push", "/usr/bin/gh pr merge", "sudo npm test", "env npm test", "NODE_OPTIONS=x npm test",
	} {
		if err := (ReviewerCapabilities{Commands: []string{command}}).Validate(); err == nil {
			t.Errorf("Validate(%q) accepted it", command)
		}
	}
}
