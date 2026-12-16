package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
)

// new-api's two balance queries: /api/usage/token tells a key what is left
// on it and is asked with the key alone (its token check takes no access
// token), /api/user/self tells the account's quota, $1 to 500000 of it, to
// the account's access token with the user's id in New-Api-User.
const (
	newAPIKeyUsage  = "/api/usage/token"
	newAPIUserSelf  = "/api/user/self"
	newAPIQuotaPath = "$data.quota / 500000"
	newAPIKeyPath   = "$data.total_available / 500000"
	// creditGrants is OpenAI's old query for what is left on an account,
	// {"total_granted":…,"total_used":…,"total_available":…} in dollars
	creditGrants = "/dashboard/billing/credit_grants"
	// sub2APIProfile is a sub2api panel's account, told to its login JWT
	sub2APIProfile = "/api/v1/user/profile"
	// sub2APIKeyUsage is a sub2api panel's usage query for a key, which
	// tells what is left on it (remaining, USD) without a login
	sub2APIKeyUsage = "/v1/usage"
)

// newAPIUserQuotaPath is the account's quota in new-api's key query, told
// to a key the relay lets ask it ("Allow querying user quota" on the key:
// token.AllowUserQuotaQuery, data.user_quota in controller/token.go's
// GetTokenUsage), in the same units.
const newAPIUserQuotaPath = "$data.user_quota.total_available / 500000"

// newAPIUserSumPath is the account's quota with its plan's beside it,
// where a relay tells both to the key: CoreCode's user_quota carries
// subscription_available, what its plan has left, beside total_available,
// the wallet, and its dashboard's 余额 is the two together. new-api itself
// sends no such field (controller/token.go's GetTokenUsage tells
// total_available and total_used), so a relay that doesn't is read as
// before. It is written as the relay's own snippet writes it, a "$"
// before each path, since the editor's found line shows it, and one
// copied from there to another relay should read as that relay's does.
const newAPIUserSumPath = "($data.user_quota.total_available + $data.user_quota.subscription_available) / 500000"

// newAPIUserSubPath is the plan's alone, where the reply tells no wallet.
const newAPIUserSubPath = "$data.user_quota.subscription_available / 500000"

// newAPIKeyField is the field of new-api's key query read for the reply
// b, and whether it is the account's. A key with a quota of its own is
// told what is left of it (data.total_available). An unlimited key has
// none to tell: new-api keeps counting its remain_quota down past 0 and
// never holds it there (model/token.go), so it was shown as a balance of
// $0 or less. The account's is read in its place when the relay tells it
// (data.user_quota), with its plan's added where the relay tells that too
// (newAPIUserSumPath), else the key is said to tell no balance. A field
// that is null, or a string that is no number, counts as not told.
func newAPIKeyField(b []byte) (string, bool, error) {
	var r struct {
		Data struct {
			Unlimited bool `json:"unlimited_quota"`
			UserQuota *struct {
				Available    any `json:"total_available"`
				Subscription any `json:"subscription_available"`
			} `json:"user_quota"`
		} `json:"data"`
	}
	if json.Unmarshal(b, &r) != nil || !r.Data.Unlimited {
		return newAPIKeyPath, false, nil
	}
	if q := r.Data.UserQuota; q != nil {
		_, wallet := number(q.Available)
		_, plan := number(q.Subscription)
		switch {
		case wallet && plan:
			return newAPIUserSumPath, true, nil
		case wallet:
			return newAPIUserQuotaPath, true, nil
		case plan:
			return newAPIUserSubPath, true, nil
		}
	}
	return "", false, errNewAPIUnlimitedKey
}

// newAPIFieldsRead is the field newAPIKeyField chose at a key's last read
// of new-api's key query, by the query and the key (hashed), so what the
// editor names as the field is the one the amount was read from: it named
// data.total_available, the key's own negative quota, while the account's
// was shown, and the editor's Use put that in.
var newAPIFieldsRead sync.Map

func newAPIFieldKey(p Provider) string {
	return keyTag("field", strings.TrimSpace(p.BalanceURL)+" "+p.Key)
}

// balanceFieldRead is field, or the field last read in its place for p's
// new-api key query with no field of the user's.
func balanceFieldRead(p Provider, field string) string {
	if strings.TrimSpace(p.BalancePath) != "" || balanceURLPath(p.BalanceURL) != newAPIKeyUsage {
		return field
	}
	if f, ok := newAPIFieldsRead.Load(newAPIFieldKey(p)); ok {
		return f.(string)
	}
	return field
}

// errNewAPIUnlimitedKey is an unlimited new-api key whose relay keeps the
// account's quota from it.
var errNewAPIUnlimitedKey = errors.New("this key has no quota of its own (unlimited), so the relay tells it no balance: turn on \"Allow querying user quota\" for the key on the relay's site, or give the account's access token and user ID in the key's Advanced")

// tokenQueries are the account queries that only a balance token can
// ask, each with the same panel's query for a key and the field magpie
// reads from the account's reply when none is given.
var tokenQueries = []struct{ account, key, field string }{
	{sub2APIProfile, sub2APIKeyUsage, "$data.balance"},
	{newAPIUserSelf, newAPIKeyUsage, newAPIQuotaPath},
}

// keyQueryOf is p asking its panel's query for a key when its Balance URL
// is an account query left without the token it needs: the token removed
// after the editor's "Use …/api/v1/user/profile" (lx_78654 on Discord),
// where the key could only be refused and the card said "Allowance
// unavailable" for good. The same panel's key query is asked with the key
// instead, its field read as that query's unless the user wrote one of
// their own. The saved URL is left as the user set it; a token pasted
// again asks the account query again. One with an Authorization or Cookie
// header of the user's own still asks it as they set it.
func keyQueryOf(p Provider) Provider {
	p = keyNotToken(p)
	if p.BalanceURL == "" || strings.TrimSpace(p.BalanceToken) != "" {
		return p
	}
	for k, v := range p.Headers {
		if strings.TrimSpace(v) != "" && (strings.EqualFold(k, "Authorization") || strings.EqualFold(k, "Cookie")) {
			return p
		}
	}
	u, err := url.Parse(strings.TrimSpace(p.BalanceURL))
	if err != nil || u.Host == "" {
		return p
	}
	path := strings.TrimRight(u.Path, "/")
	for _, q := range tokenQueries {
		base, ok := strings.CutSuffix(path, q.account)
		if !ok {
			continue
		}
		u.Path, u.RawPath, u.RawQuery, u.Fragment = base+q.key, "", "", ""
		p.BalanceURL = u.String()
		if f := strings.TrimSpace(p.BalancePath); f == q.field {
			p.BalancePath = ""
		}
		return p
	}
	return p
}

// balanceURLPath is a balance URL's path, without a slash at its end.
func balanceURLPath(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return strings.TrimRight(u.Path, "/")
}

// errKeyUsageWithToken is a balance token beside new-api's query for a key,
// which never takes it: asked, it could only be refused, so what to name in
// its place is said instead.
func errKeyUsageWithToken(raw string) error {
	self := newAPIUserSelf
	if u, err := url.Parse(strings.TrimSpace(raw)); err == nil && u.Host != "" {
		self = u.Scheme + "://" + u.Host + newAPIUserSelf
	}
	return errKeyQueryWithToken(raw, self, newAPIQuotaPath, "access token")
}

// errSub2APIKeyUsageWithToken is a login token beside sub2api's query for a
// key, which takes the key alone as new-api's does: the panel's query for
// the account is named in its place.
func errSub2APIKeyUsageWithToken(raw string) error {
	profile := sub2APIProfile
	if u, err := url.Parse(strings.TrimSpace(raw)); err == nil && u.Host != "" {
		profile = u.Scheme + "://" + u.Host + sub2APIProfile
	}
	return errKeyQueryWithToken(raw, profile, "$data.balance", "login token")
}

// errKeyQueryWithToken is a balance token beside a panel's query for a key
// (new-api's /api/usage/token, sub2api's /v1/usage), which never takes it:
// what to name in its place is said.
func errKeyQueryWithToken(raw, accountURL, accountField, token string) error {
	return fmt.Errorf("the Balance URL %s takes the API key, not the %s: set it to %s (Balance field %s) for the account's balance, or remove the token for the key's own", raw, token, accountURL, accountField)
}

// balanceRefusal is what a reply of {"success":false,"message":…} says, a
// new-api relay's way of turning a request down, with a 401 and a 200
// alike; a reply without the two is not one.
func balanceRefusal(b []byte) (string, bool) {
	var r struct {
		Success *bool  `json:"success"`
		Message string `json:"message"`
	}
	if json.Unmarshal(b, &r) != nil || r.Success == nil || *r.Success || strings.TrimSpace(r.Message) == "" {
		return "", false
	}
	return strings.TrimSpace(r.Message), true
}

// newAPIUserHint puts what to do before a new-api refusal about the
// New-Api-User header, which its /api/user/self wants beside the access
// token ("无权进行此操作，未提供 New-Api-User", "Unauthorized, New-Api-User
// header not provided", or its format error or mismatch); any other
// message is left as it came.
func newAPIUserHint(msg string) string {
	if !strings.Contains(strings.ToLower(msg), "new-api-user") {
		return msg
	}
	return "fill in your user ID (shown in the site's personal settings) under this provider's Account balance, beside its access token; the relay said: " + msg
}

// sub2APIKeyLimits says the provider's Balance URL is a sub2api panel's
// query for a key, whose reply tells the key's own limits when it has
// some.
func sub2APIKeyLimits(p Provider) bool {
	p = keyQueryOf(p)
	return p.BalanceURL != "" && balanceURLPath(p.BalanceURL) == sub2APIKeyUsage
}
