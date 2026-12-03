package harness

import "encoding/xml"

// reminderText 读回一段只有文字的 <system-reminder>; 不是时 ok 为 false.
func reminderText(text string) (string, bool) {
	var r systemReminder
	if xml.Unmarshal([]byte(text), &r) != nil || r.Notice != nil {
		return "", false
	}
	return r.Text, true
}
