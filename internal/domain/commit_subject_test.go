package domain

import "testing"

func TestCommitSubject(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"keeps imperative verb", "Add a Reverse(s string) string function to package strutil that reverses runes. More text.", "Add a Reverse(s string) string function to package strutil"},
		{"first person", "I want to build a CLI", "Build a CLI"},
		{"politeness", "please add x", "Add x"},
		{"politeness with comma", "Please, add x", "Add x"},
		{"curly apostrophe", "I’d like to add dark mode", "Add dark mode"},
		{"name with inner capital", "iOS widget for the timer", "iOS widget for the timer"},
		{"lets", "let's create a parser, fast", "Create a parser"},
		{"lowercase start", "implement caching", "Implement caching"},
		{"empty", "   ", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := CommitSubject(c.in); got != c.want {
				t.Fatalf("CommitSubject(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
	t.Run("long trimmed at word boundary", func(t *testing.T) {
		in := "Add a thing that does many wonderful and quite lengthy operations across every package"
		want := "Add a thing that does many wonderful and quite lengthy"
		if got := CommitSubject(in); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})
}
