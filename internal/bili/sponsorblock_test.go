package bili

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 空降助手 (#278) sends the server only a 4-digit hash prefix, asks for every
// category, and makes one request for the parts of a video asked at once.
func TestSponsorClientQueriesByPrefixOnce(t *testing.T) {
	t.Parallel()
	const bvid = "BV1bY4y1v7Mb"
	var hits atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		<-release
		var cats, actions []string
		json.Unmarshal([]byte(r.URL.Query().Get("categories")), &cats)
		json.Unmarshal([]byte(r.URL.Query().Get("actionTypes")), &actions)
		if r.URL.Path != "/api/skipSegments/"+SponsorPrefix(bvid) || len(r.URL.Query()) != 2 ||
			!slices.Equal(cats, SponsorCategories) || !slices.Contains(actions, "full") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		io.WriteString(w, `[{"videoID":"BV1other0000","segments":[]},{"videoID":"`+bvid+`","segments":[
			{"UUID":"b","cid":222,"category":"intro","actionType":"skip","segment":[100.5,110]},
			{"UUID":"a","cid":"111","category":"sponsor","segment":[12,34.25]},
			{"UUID":"bad","cid":"111","category":"sponsor","actionType":"skip","segment":[50,40]}]}]`)
	}))
	defer srv.Close()
	c := &SponsorClient{HTTP: srv.Client()}

	var wg sync.WaitGroup
	got := make([][]SponsorSegment, 3)
	errs := make([]error, 3)
	for i := range got {
		wg.Go(func() { got[i], errs[i] = c.Segments(context.Background(), srv.URL+"/", bvid) })
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	want := []SponsorSegment{
		{UUID: "a", CID: 111, Category: "sponsor", Action: "skip", Start: 12 * time.Second, End: 34250 * time.Millisecond},
		{UUID: "b", CID: 222, Category: "intro", Action: "skip", Start: 100500 * time.Millisecond, End: 110 * time.Second},
	}
	for i := range got {
		if errs[i] != nil || !slices.Equal(got[i], want) {
			t.Fatalf("caller %d: %+v, %v", i, got[i], errs[i])
		}
	}
	if _, err := c.Segments(context.Background(), srv.URL+"/api", bvid); err != nil || hits.Load() != 1 {
		t.Fatalf("asked the server %d times, %v", hits.Load(), err)
	}
}

// 测试连接 passes on a server with nothing for the prefix (404) and fails on
// a web page.
func TestSponsorClientCheck(t *testing.T) {
	t.Parallel()
	empty := httptest.NewServer(http.NotFoundHandler())
	defer empty.Close()
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "<html>login</html>")
	}))
	defer page.Close()
	c := &SponsorClient{}
	if err := c.Check(context.Background(), empty.URL); err != nil {
		t.Fatalf("a server with no segments: %v", err)
	}
	if err := c.Check(context.Background(), page.URL); err == nil {
		t.Fatal("a web page passed")
	}
	if err := c.Check(context.Background(), "bsb.example.com"); err == nil {
		t.Fatal("an address without http(s) passed")
	}
}
