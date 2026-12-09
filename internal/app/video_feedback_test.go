package app

import (
	"testing"

	"douyin/internal/dy"
)

// #260: a recommendation Douyin holds for identity verification brings the
// verification up, to be sent again once passed.
func TestVideoFeedbackHeldForPassportOpensVerification(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 1)
	p.list[0].v.ID = "1"
	ready(t, p.list[0])
	a := withRoots(&app{pages: []*page{p}, posted: make(chan func(), 8), signedIn: true})
	a.web.a = a
	a.setRecommended = func(string, bool) error { return &dy.PassportError{} }
	tt := newTester(a)
	tt.Frame()
	for _, label := range []string{"更多", "推荐给朋友"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	// No window in tests: the verification page cannot open, which shows it was asked for.
	waitFor(t, a, tt, func() bool { return tt.HasText("验证页打不开：窗口还没打开") })
	if a.videoRecommended(p.list[0]) {
		t.Fatal("a held recommendation shows as done")
	}
}
