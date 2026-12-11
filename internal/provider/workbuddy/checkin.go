package workbuddy

import (
	"sync"
)

// WorkBuddy's check-in answers, the codes its claim refuses with.
const (
	CheckinAlready    = 1001 // today's is in already
	CheckinIneligible = 1002 // the account can't take part
	CheckinEnded      = 1003 // the event is over
)

// CheckinStatus is the event as an account sees it.
type CheckinStatus struct {
	Active         bool  `json:"active"`
	TodayCheckedIn bool  `json:"today_checked_in"`
	StreakDays     wbNum `json:"streak_days"`
	DailyCredit    wbNum `json:"daily_credit"`
	TodayCredit    wbNum `json:"today_credit"`
}

// CheckinClaim is what a claim gave.
type CheckinClaim struct {
	Credit        wbNum  `json:"credit"`
	StreakDays    wbNum  `json:"streak_days"`
	IsStreakDay   bool   `json:"is_streak_day"`
	CreditDelayed bool   `json:"credit_delayed"`
	Message       string `json:"message"`
}

// CheckinMu keeps two check-ins in one magpie (the loop and a press of
// the CLI's) from asking for one account at once.
var CheckinMu sync.Mutex
