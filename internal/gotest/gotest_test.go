package gotest

import "testing"

const stream = `image: golang:1.25
exit code 1
{"Action":"start","Package":"p"}
{"Action":"run","Package":"p","Test":"TestA"}
{"Action":"output","Package":"p","Test":"TestA","Output":"--- FAIL: TestA (0.00s)\n"}
{"Action":"fail","Package":"p","Test":"TestA"}
{"Action":"run","Package":"p","Test":"TestB"}
{"Action":"pass","Package":"p","Test":"TestB"}
{"Action":"pass","Package":"p","Test":"TestA"}
{"Action":"fail","Package":"p"}
{"ImportPath":"q [q.test]","Action":"build-output","Output":"q/q.go:1:1: boom\n"}
{"ImportPath":"q [q.test]","Action":"build-fail"}
not json at all
{"Action":"surprise","Package":"p","Test":"TestC"}
`

func TestResultsKeepAFailureSticky(t *testing.T) {
	got := Results(stream)
	want := []Result{{"p", "TestA", "failed"}, {"p", "TestB", "passed"}}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("result %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestEventsSkipLinesThatAreNotEvents(t *testing.T) {
	evs := Events(stream)
	if len(evs) != 10 { // not the header lines, the text line, or the unknown Action
		t.Fatalf("got %d events, want 10: %+v", len(evs), evs)
	}
	last := evs[len(evs)-1]
	if last.Action != "build-fail" || last.ImportPath != "q [q.test]" {
		t.Fatalf("last event = %+v", last)
	}
}

func TestPlainLinesAreTheTextBetweenTheEvents(t *testing.T) {
	got := PlainLines("# pkg [pkg.test]\npkg/a.go:8:9: undefined: summ\n\n" +
		`{"Action":"start","Package":"pkg"}` + "\n" + `{"Action":"fail","Package":"pkg"}` + "\n")
	if len(got) != 2 || got[0] != "# pkg [pkg.test]" || got[1] != "pkg/a.go:8:9: undefined: summ" {
		t.Fatalf("got %q", got)
	}
}

func TestLooksLikeJSON(t *testing.T) {
	for in, want := range map[string]bool{
		stream: true,
		"image: x\n" + `{"ImportPath":"q","Action":"build-output","Output":"x\n"}`: true,
		`{"a":1}`:           false,
		"ok  \tpkg\t0.1s":   false,
		"":                  false,
		`{"Action":"nope"}`: false,
	} {
		if got := LooksLikeJSON(in); got != want {
			t.Errorf("LooksLikeJSON(%q) = %v, want %v", in, got, want)
		}
	}
}
