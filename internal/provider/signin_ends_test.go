package provider

import (
	"testing"
	"time"
)

// A Claude account's card says when its sign-in ends once that is within
// claudeEndsWithin; further off, or a remote magpie's card, it says nothing
// of it.
func TestClaudeSignInEndsOnCard(t *testing.T) {
	_, side := claudeAuthFixture(t, "")
	now := time.Now()
	creds := func(ends time.Time) {
		side.Auth = mustJSONRaw(t, map[string]any{"claudeAiOauth": map[string]any{
			"accessToken": "old-access", "refreshToken": "old-refresh",
			"expiresAt": now.Add(time.Hour).UnixMilli(), "refreshTokenExpiresAt": ends.UnixMilli(), "subscriptionType": "max",
		}})
		setSideClaude(t, side)
	}
	cards := []SubscriptionQuota{{Provider: "claude", User: "Side@example.com"}, {Provider: "claude", User: side.User, From: "far"}}
	ends := now.Add(2 * 24 * time.Hour)
	creds(ends)
	got := withSignInEnds(cards, now)
	if got[0].SignInEnds == nil || !got[0].SignInEnds.Equal(time.UnixMilli(ends.UnixMilli())) {
		t.Fatalf("card of a sign-in ending in 2 days: %v", got[0].SignInEnds)
	}
	if got[1].SignInEnds != nil || cards[0].SignInEnds != nil {
		t.Fatalf("a remote card told, or the cards given written into: %v %v", got[1].SignInEnds, cards[0].SignInEnds)
	}
	creds(now.Add(20 * 24 * time.Hour))
	if got := withSignInEnds(got, now); got[0].SignInEnds != nil {
		t.Fatalf("card of a sign-in 20 days from its end: %v", got[0].SignInEnds)
	}
}
