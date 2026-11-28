package joinurl

import "testing"

func TestFind(t *testing.T) {
	tests := []struct {
		title string
		want  string
	}{
		{"Q3 review — Chrome — https://meet.google.com/abc-defg-hij", "https://meet.google.com/abc-defg-hij"},
		{"Zoom Meeting https://us02web.zoom.us/j/1234567890", "https://us02web.zoom.us/j/1234567890"},
		{"https://teams.microsoft.com/l/meetup-join/19%3ameeting_XYZ", "https://teams.microsoft.com/l/meetup-join/19%3ameeting_XYZ"},
		{"Join https://acme.webex.com/meet/ada now", "https://acme.webex.com/meet/ada"},
		{"", ""},
		{"plain title with no URL", ""},
	}
	for _, tt := range tests {
		if got := Find(tt.title); got != tt.want {
			t.Errorf("Find(%q) = %q, want %q", tt.title, got, tt.want)
		}
	}
}
