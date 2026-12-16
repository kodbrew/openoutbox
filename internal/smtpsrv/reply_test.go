package smtpsrv

import (
	"strings"
	"testing"
)

// The reasons a sender policy gives map to clear SMTP answers.
func TestReplyReasons(t *testing.T) {
	for reason, want := range map[string]string{
		"default_from_not_allowed": "default From address is no longer allowed",
		"reply_to_not_allowed":     "Reply-To address not allowed",
		"sender_not_allowed":       "Sender not allowed",
	} {
		e := reply(reason)
		if e.Code != 550 || e.EnhancedCode != [3]int{5, 7, 1} || !strings.Contains(e.Message, want) {
			t.Errorf("%s: %d %v %q", reason, e.Code, e.EnhancedCode, e.Message)
		}
	}
}
