package meetingtitle

import "testing"

func TestClean(t *testing.T) {
	for title, want := range map[string]string{
		"Planning sync | Microsoft Teams":                          "Planning sync",
		"Meeting join | Planning sync | Microsoft Teams":           "Planning sync",
		"Meeting compact view | RAG Sync | Microsoft Teams":        "RAG Sync",
		"RAG Sync | Microsoft Teams - Google Chrome":               "RAG Sync",
		"RAG Sync | Microsoft Teams - Work - Microsoft\u200b Edge": "RAG Sync",
		"RAG Sync | Microsoft Teams — Mozilla Firefox":             "RAG Sync",
		"Microsoft Teams":                     "",
		"Calendar | Microsoft Teams":          "",
		"Chat | Kai Moreno | Microsoft Teams": "",
		"Kai Moreno | Microsoft Teams":        "Kai Moreno",
		"Zoom Meeting":                        "",
		"":                                    "",
		"Re - design - review":                "Re - design - review",
	} {
		if got := Clean(title); got != want {
			t.Errorf("Clean(%q) = %q, want %q", title, got, want)
		}
	}
}
