package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baojie/tibi/internal/store"
	"github.com/baojie/tibi/internal/testutil"
	"github.com/baojie/tibi/internal/testutil/testimg"
)

// Two users on one instance. Alice has every scope but
// admin, so whatever she is refused below is refused because it is Bob's.
type twoUsers struct {
	*testutil.Env
	aliceID, bobID                     int64
	alice, bob, bobPhone, admin, owner string
}

func newTwoUsers(t *testing.T) *twoUsers {
	e := &twoUsers{Env: testutil.New(t, nil)}
	e.aliceID, e.bobID = e.User("alice"), e.User("bob")
	e.alice = e.UserToken(e.aliceID, "alice-laptop", "upload", "delete", "read_private")
	e.bob = e.UserToken(e.bobID, "bob-laptop", "upload", "delete", "read_private")
	e.bobPhone = e.UserToken(e.bobID, "bob-phone", "upload")
	e.admin = e.Token("operator", "admin")
	e.owner = e.Token("owner-laptop", "upload", "delete", "read_private")
	return e
}

func (e *twoUsers) listIDs(t *testing.T, tok, query string) []string {
	t.Helper()
	code, b := api(t, e.Env, tok, "GET", "/api/v1/items"+query, nil)
	var page struct{ Items []fullItem }
	if code != 200 || json.Unmarshal(b, &page) != nil {
		t.Fatalf("list%s: %d %s", query, code, b)
	}
	return ids(page.Items...)
}

func (e *twoUsers) newCollection(t *testing.T, tok string, body map[string]any) collJSON {
	t.Helper()
	code, b := api(t, e.Env, tok, "POST", "/api/v1/collections", body)
	var c collJSON
	if code != 201 || json.Unmarshal(b, &c) != nil {
		t.Fatalf("create collection: %d %s", code, b)
	}
	return c
}

func TestUsersListAndSearch(t *testing.T) {
	e := newTwoUsers(t)
	a := up(t, e.Env, e.alice, "?source=cli", []byte("walrus of alice\n"))
	b1 := up(t, e.Env, e.bob, "?source=cli", []byte("walrus of bob\n"))
	b2 := up(t, e.Env, e.bob, "?visibility=private", []byte("private walrus of bob\n"))
	b3 := up(t, e.Env, e.bob, "?burn_after_read=1&title=walrus", []byte("burn\n"))
	b4 := up(t, e.Env, e.bobPhone, "?visibility=private", []byte("walrus from the phone\n"))
	c := e.newCollection(t, e.bob, map[string]any{"items": []string{b1.ID}})

	if got := e.listIDs(t, e.alice, ""); !eq(got, ids(a)) {
		t.Errorf("alice lists %v", got)
	}
	if got := search(t, e.Env, e.alice, "walrus", ""); !eq(got, ids(a)) {
		t.Errorf("alice finds %v", got)
	}
	for _, q := range []string{"?collection=" + c.ID, "?kind=text&collection=" + c.ID} {
		if got := e.listIDs(t, e.alice, q); len(got) != 0 {
			t.Errorf("alice lists %v with %s", got, q)
		}
	}
	if got := e.listIDs(t, e.alice, "?source=cli&kind=text"); !eq(got, ids(a)) {
		t.Errorf("alice lists %v by source", got)
	}
	if got := e.listIDs(t, e.owner, ""); len(got) != 0 {
		t.Errorf("the initial user lists %v", got)
	}
	// Bob's tokens share his items, the private ones by scope.
	if got := e.listIDs(t, e.bob, ""); !eq(got, ids(b1, b2, b3, b4)) {
		t.Errorf("bob lists %v", got)
	}
	if got := e.listIDs(t, e.bobPhone, ""); !eq(got, ids(b1, b4)) {
		t.Errorf("bob's phone lists %v", got)
	}
	if got := search(t, e.Env, e.bobPhone, "walrus", ""); !eq(got, ids(b1, b4)) {
		t.Errorf("bob's phone finds %v", got)
	}
	// A cursor from Bob's list opens nothing of his.
	_, pb := api(t, e.Env, e.bob, "GET", "/api/v1/items?limit=1", nil)
	var page struct {
		Next string `json:"next_cursor"`
	}
	json.Unmarshal(pb, &page)
	if got := e.listIDs(t, e.alice, "?cursor="+url.QueryEscape(page.Next)); !eq(got, ids(a)) {
		t.Errorf("alice lists %v with bob's cursor", got)
	}
}

func TestUsersItemByID(t *testing.T) {
	e := newTwoUsers(t)
	for _, query := range []string{"", "?visibility=private", "?burn_after_read=1"} {
		it := up(t, e.Env, e.bob, query, []byte("bob's\n"))
		p := "/api/v1/items/" + it.ID
		for _, c := range []struct {
			method, path string
			body         any
		}{
			{"GET", p, nil},
			{"PATCH", p, map[string]string{"title": "mine now"}},
			{"PATCH", p, map[string]string{"visibility": "private"}},
			{"PATCH", p, map[string]string{"expires": "1s"}},
			{"DELETE", p, nil},
			{"POST", p + "/share-link", nil},
		} {
			if code, b := api(t, e.Env, e.alice, c.method, c.path, c.body); code != 404 || !strings.Contains(string(b), "no such item") {
				t.Errorf("%s %s%s by alice: %d %s", c.method, c.path, query, code, b)
			}
		}
		code, b := api(t, e.Env, e.bob, "GET", p, nil)
		var after fullItem
		json.Unmarshal(b, &after)
		if code != 200 || after.Title != "" || after.ExpiresAt != nil || after.Visibility != it.Visibility {
			t.Errorf("bob's item after alice: %d %s", code, b)
		}
		if code, _ := api(t, e.Env, e.bob, "DELETE", p, nil); code != 204 {
			t.Errorf("bob deletes his own: %d", code)
		}
	}
}

func TestUsersSlug(t *testing.T) {
	e := newTwoUsers(t)
	bobs := up(t, e.Env, e.bob, "?slug=report", []byte("bob's\n"))
	mine := up(t, e.Env, e.alice, "?slug=other", []byte("alice's\n"))
	target := func() string {
		resp, err := noFollow().Get(e.Srv.URL + "/s/report")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.Header.Get("Location")
	}
	if resp, b := upload(t, e.Env, e.alice, "?slug=report", []byte("x")); resp.StatusCode != 400 || !strings.Contains(string(b), "already in use") {
		t.Errorf("upload takes bob's slug: %d %s", resp.StatusCode, b)
	}
	if code, b := api(t, e.Env, e.alice, "PATCH", "/api/v1/items/"+mine.ID, map[string]string{"slug": "report", "title": "changed"}); code != 400 || !strings.Contains(string(b), "already in use") {
		t.Errorf("patch takes bob's slug: %d %s", code, b)
	}
	if _, b := api(t, e.Env, e.alice, "GET", "/api/v1/items/"+mine.ID, nil); !strings.Contains(string(b), `"slug":"other"`) || strings.Contains(string(b), "changed") {
		t.Errorf("refused patch left traces: %s", b)
	}
	if r := tusCreate(t, e.Env, e.alice, "3", map[string]string{"slug": "report"}); r.StatusCode != 400 {
		t.Errorf("resumable upload takes bob's slug: %d", r.StatusCode)
	}
	// Not even an admin moves it between users.
	if code, _ := api(t, e.Env, e.admin, "PATCH", "/api/v1/items/"+mine.ID, map[string]string{"slug": "report"}); code != 400 {
		t.Errorf("admin moves bob's slug: %d", code)
	}
	if got := target(); got != "/"+bobs.ID {
		t.Fatalf("slug now points to %s", got)
	}
	// Within a user it moves; once released it is free.
	b2 := up(t, e.Env, e.bobPhone, "?slug=report", []byte("bob's second\n"))
	if got := target(); got != "/"+b2.ID {
		t.Fatalf("slug did not move within bob's items: %s", got)
	}
	api(t, e.Env, e.bob, "DELETE", "/api/v1/items/"+b2.ID, nil)
	a2 := up(t, e.Env, e.alice, "?slug=report", []byte("x"))
	if got := target(); got != "/"+a2.ID {
		t.Fatalf("released slug: %s", got)
	}
}

func TestUsersFork(t *testing.T) {
	e := newTwoUsers(t)
	open := up(t, e.Env, e.bob, "?title=Open&source_url=https%3A%2F%2Fexample.com%2Fsrc", []byte("v1\n"))
	private := up(t, e.Env, e.bob, "?visibility=private&title=Secret", []byte("v1\n"))
	burn := up(t, e.Env, e.bob, "?burn_after_read=1&title=Secret", []byte("v1\n"))

	code, b := forkReq(t, e.Env, e.alice, open.ID, "v2\n")
	var f fullItem
	json.Unmarshal(b, &f)
	if code != 201 || f.Title != "Open" || strings.Contains(string(b), "example.com") || !strings.Contains(string(b), `"forked_from":"`+open.ID) {
		t.Fatalf("fork of an open item: %d %s", code, b)
	}
	// The fork is Alice's alone.
	if got := e.listIDs(t, e.alice, ""); !eq(got, ids(f)) {
		t.Errorf("alice lists %v", got)
	}
	if code, _ := api(t, e.Env, e.bob, "GET", "/api/v1/items/"+f.ID, nil); code != 404 {
		t.Errorf("bob sees alice's fork: %d", code)
	}
	for _, it := range []fullItem{private, burn} {
		if code, b := forkReq(t, e.Env, e.alice, it.ID, "v2\n"); code != 404 || strings.Contains(string(b), "Secret") {
			t.Errorf("fork of a closed item: %d %s", code, b)
		}
		if code, _ := forkReq(t, e.Env, e.bob, it.ID, "v2\n"); code != 201 {
			t.Errorf("bob forks his own: %d", code)
		}
	}
}

func TestUsersCollections(t *testing.T) {
	e := newTwoUsers(t)
	bobs := up(t, e.Env, e.bob, "", []byte("bob's\n"))
	loose := up(t, e.Env, e.bob, "", []byte("bob's, in no collection\n"))
	mine := up(t, e.Env, e.alice, "", []byte("alice's\n"))
	for _, vis := range []string{"unlisted", "private"} {
		body := map[string]any{"title": "Family", "visibility": vis}
		if vis == "unlisted" {
			body["items"] = []string{bobs.ID}
		}
		c := e.newCollection(t, e.bob, body)
		p := "/api/v1/collections/" + c.ID
		for _, r := range []struct {
			method string
			body   any
		}{{"GET", nil}, {"PATCH", map[string]string{"title": "x"}}, {"PATCH", map[string]any{"items": []string{}}}, {"DELETE", nil}} {
			if code, b := api(t, e.Env, e.alice, r.method, p, r.body); code != 404 || strings.Contains(string(b), "Family") {
				t.Errorf("%s of bob's %s collection: %d %s", r.method, vis, code, b)
			}
		}
		for who, tok := range map[string]string{"alice": e.alice, "admin": e.admin} {
			if resp, b := upload(t, e.Env, tok, "?collection="+c.ID, []byte("injected")); resp.StatusCode != 400 || strings.Contains(string(b), "Family") {
				t.Errorf("%s uploads into bob's %s collection: %d %s", who, vis, resp.StatusCode, b)
			}
		}
		if code, b := api(t, e.Env, e.bobPhone, "GET", p, nil); (code == 200) != (vis == "unlisted") {
			t.Errorf("bob's phone, %s: %d %s", vis, code, b)
		}
	}
	// Nobody gathers another user's item, which deleting the collection
	// would delete.
	for who, tok := range map[string]string{"alice": e.alice, "admin": e.admin} {
		if code, b := api(t, e.Env, tok, "POST", "/api/v1/collections", map[string]any{"items": []string{loose.ID}}); code != 400 || !strings.Contains(string(b), "no such item") {
			t.Errorf("%s gathers bob's item: %d %s", who, code, b)
		}
	}
	e.newCollection(t, e.alice, map[string]any{"title": "Alice's", "items": []string{mine.ID}})
	for tok, want := range map[string]int{e.alice: 1, e.bob: 2, e.bobPhone: 1, e.owner: 0, e.admin: 0} {
		_, b := api(t, e.Env, tok, "GET", "/api/v1/collections", nil)
		if got := strings.Count(string(b), `"item_count"`); got != want {
			t.Errorf("%d collections listed, want %d: %s", got, want, b)
		}
	}
	if status(t, bobs.URL, "") != 200 || status(t, loose.URL, "") != 200 {
		t.Error("bob's items are gone")
	}
}

func TestUsersPublicPages(t *testing.T) {
	e := newTwoUsers(t)
	open := up(t, e.Env, e.bob, "", []byte("open\n"))
	private := up(t, e.Env, e.bob, "?visibility=private&filename=p.png&slug=hidden-pic", testimg.PNG(8, 8))
	burn := up(t, e.Env, e.bob, "?burn_after_read=1&filename=b.png", testimg.PNG(9, 9))
	mixed := e.newCollection(t, e.bob, map[string]any{"title": "Mixed", "items": []string{open.ID, private.ID}})
	closed := e.newCollection(t, e.bob, map[string]any{"title": "Closed", "visibility": "private"})
	base := e.Srv.URL + "/"

	// Links work for anyone, whatever token comes along.
	for _, tok := range []string{"", e.alice, e.bob, e.admin} {
		for _, p := range []string{open.ID, open.ID + ".txt", open.ID + "/raw", open.ID + "/dl", "c/" + mixed.ID} {
			if c := status(t, base+p, tok); c != 200 {
				t.Errorf("/%s: %d", p, c)
			}
		}
	}
	secret := []string{private.ID, private.ID + ".png", private.ID + "/raw", private.ID + "/dl", private.ID + "/thumb",
		"s/hidden-pic", "c/" + closed.ID, burn.ID + "/raw", burn.ID + "/dl", burn.ID + ".png", burn.ID + "/thumb"}
	for _, p := range secret {
		for who, want := range map[string]int{"": 404, e.alice: 404, e.owner: 404, e.bobPhone: 404, e.bob: 200, e.admin: 200} {
			if c := status(t, base+p, who); c != want && !(strings.HasPrefix(p, "s/") && want == 200 && c == 302) {
				t.Errorf("/%s: %d, want %d", p, c, want)
			}
		}
	}
	// The private member shows only to its owner.
	for tok, want := range map[string]bool{e.alice: false, e.bob: true} {
		if _, page := getAs(t, base+"c/"+mixed.ID, tok); strings.Contains(string(page), private.ID) != want {
			t.Errorf("private member in the collection page: want %v", want)
		}
	}
	// Alice's read_private token gets the burn notice, not the content.
	if _, page := getAs(t, base+burn.ID, e.alice); !strings.Contains(string(page), "/reveal") {
		t.Error("another user's token skips the burn notice")
	}
	// A signed link still opens the private item for anyone.
	_, b := api(t, e.Env, e.bob, "POST", "/api/v1/items/"+private.ID+"/share-link", nil)
	var link struct{ URL string }
	json.Unmarshal(b, &link)
	if status(t, link.URL, "") != 200 || status(t, link.URL, e.alice) != 200 {
		t.Error("signed link refused")
	}
}

func TestUsersSourceURL(t *testing.T) {
	e := newTwoUsers(t)
	it := up(t, e.Env, e.bob, "?source_url=https%3A%2F%2Fexample.com%2Fsrc", []byte("x\n"))
	for tok, want := range map[string]bool{e.bob: true, e.bobPhone: false, e.admin: true, e.alice: false} {
		if _, b := api(t, e.Env, tok, "GET", "/api/v1/items/"+it.ID, nil); strings.Contains(string(b), "example.com") != want {
			t.Errorf("source_url visible, want %v: %s", want, b)
		}
	}
}

func TestUsersResumable(t *testing.T) {
	e := newTwoUsers(t)
	data := []byte("resumable\n")
	start := func() (string, string) {
		loc := tusCreate(t, e.Env, e.bob, itoa(len(data)), map[string]string{"filename": "r.txt", "visibility": "private"}).Header.Get("Location")
		return loc, strings.TrimPrefix(loc, e.Cfg.BaseURL)
	}
	tus := func(tok, method, loc string) int {
		req, _ := http.NewRequest(method, loc, nil)
		req.Header.Set("Tus-Resumable", "1.0.0")
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	loc, path := start()
	if h, p, d := tus(e.alice, "HEAD", loc), tusPatch(t, e.alice, loc, 0, data).StatusCode, tus(e.alice, "DELETE", loc); h != 404 || p != 404 || d != 404 {
		t.Errorf("alice on bob's upload: HEAD %d, PATCH %d, DELETE %d", h, p, d)
	}
	if r := tusPatch(t, e.bob, loc, 0, data); r.StatusCode != 204 {
		t.Fatalf("bob's own: %d", r.StatusCode)
	}
	if code, _ := api(t, e.Env, e.alice, "GET", path+"/item", nil); code != 404 {
		t.Errorf("alice reads bob's finished upload: %d", code)
	}
	// Finished by an admin token, the item is still Bob's.
	loc, _ = start()
	if r := tusPatch(t, e.admin, loc, 0, data); r.StatusCode != 204 {
		t.Fatalf("admin: %d", r.StatusCode)
	}
	if b, o := e.listIDs(t, e.bob, ""), e.listIDs(t, e.admin, ""); len(b) != 2 || len(o) != 0 {
		t.Errorf("after the admin finished it: bob %v, operator %v", b, o)
	}
	// Nor can it be finished once Bob is disabled.
	loc, _ = start()
	e.Instance.Store.DisableUser(context.Background(), "bob")
	if r := tusPatch(t, e.bob, loc, 0, data); r.StatusCode != 401 {
		t.Errorf("disabled user's PATCH: %d", r.StatusCode)
	}
	if r := tusPatch(t, e.admin, loc, 0, data); r.StatusCode != 401 {
		t.Errorf("admin finishes a disabled user's upload: %d", r.StatusCode)
	}
	e.Instance.Store.EnableUser(context.Background(), "bob")
	if got := e.listIDs(t, e.bob, ""); len(got) != 2 {
		t.Errorf("upload finished while disabled: %v", got)
	}
}

func TestUsersAdmin(t *testing.T) {
	e := newTwoUsers(t)
	a := up(t, e.Env, e.alice, "?visibility=private", []byte("walrus a\n"))
	b := up(t, e.Env, e.bob, "", []byte("walrus b\n"))
	o := up(t, e.Env, e.owner, "", []byte("walrus o\n"))
	e.newCollection(t, e.alice, map[string]any{"title": "A", "visibility": "private"})

	// By default an admin token too lists only its own user's.
	if got := e.listIDs(t, e.admin, ""); !eq(got, ids(o)) {
		t.Errorf("admin lists %v", got)
	}
	if got := search(t, e.Env, e.admin, "walrus", ""); !eq(got, ids(o)) {
		t.Errorf("admin finds %v", got)
	}
	if got := e.listIDs(t, e.admin, "?all=1"); !eq(got, ids(a, b, o)) {
		t.Errorf("admin lists all: %v", got)
	}
	if got := search(t, e.Env, e.admin, "walrus", "&all=1"); !eq(got, ids(a, b, o)) {
		t.Errorf("admin finds all: %v", got)
	}
	if _, body := api(t, e.Env, e.admin, "GET", "/api/v1/collections?all=1", nil); !strings.Contains(string(body), `"user":"alice"`) {
		t.Errorf("admin's collections: %s", body)
	}
	for _, p := range []string{"/api/v1/items?all=1", "/api/v1/search?q=walrus&all=1", "/api/v1/collections?all=true"} {
		if code, _ := api(t, e.Env, e.alice, "GET", p, nil); code != 403 {
			t.Errorf("%s by alice: %d", p, code)
		}
	}
	// By ID, with the owner's name, which others do not get.
	if code, body := api(t, e.Env, e.admin, "GET", "/api/v1/items/"+a.ID, nil); code != 200 || !strings.Contains(string(body), `"user":"alice"`) {
		t.Errorf("admin reads alice's: %d %s", code, body)
	}
	if _, body := api(t, e.Env, e.alice, "GET", "/api/v1/items/"+a.ID, nil); strings.Contains(string(body), `"user"`) {
		t.Errorf("user name for a plain token: %s", body)
	}
	if code, _ := api(t, e.Env, e.admin, "DELETE", "/api/v1/items/"+b.ID, nil); code != 204 {
		t.Errorf("admin deletes bob's: %d", code)
	}
}

func TestUserQuota(t *testing.T) {
	e := newTwoUsers(t)
	ctx := context.Background()
	st := e.Instance.Store
	q := int64(1000)
	if err := st.SetUserQuota(ctx, "bob", &q); err != nil {
		t.Fatal(err)
	}
	small := int64(300)
	limited, _, err := st.CreateToken(ctx, e.bobID, "bob-agent", []string{"upload"}, &small)
	if err != nil {
		t.Fatal(err)
	}
	up(t, e.Env, e.alice, "", make([]byte, 5000)) // not Bob's
	first := up(t, e.Env, e.bob, "", make([]byte, 600))
	if resp, b := upload(t, e.Env, e.bobPhone, "", make([]byte, 500)); resp.StatusCode != 413 || !strings.Contains(string(b), "user's upload quota exceeded: 600 B of 1000 B") {
		t.Fatalf("second token over the user's quota: %d %s", resp.StatusCode, b)
	}
	if resp, b := upload(t, e.Env, limited, "", make([]byte, 350)); resp.StatusCode != 413 || !strings.Contains(string(b), "token's upload quota") {
		t.Fatalf("over the token's own quota: %d %s", resp.StatusCode, b)
	}
	_, w := api(t, e.Env, e.bobPhone, "GET", "/api/v1/whoami", nil)
	for _, s := range []string{`"name":"bob-phone"`, `"user":"bob"`, `"used_bytes":0`, `"user_used_bytes":600`, `"user_quota_bytes":1000`, `"quota_bytes":null`} {
		if !strings.Contains(string(w), s) {
			t.Errorf("whoami lacks %s: %s", s, w)
		}
	}
	// Another token's unfinished upload counts, and so does a fork.
	loc := tusCreate(t, e.Env, e.bobPhone, "300", nil).Header.Get("Location")
	if r := tusCreate(t, e.Env, e.bob, "200", nil); r.StatusCode != 413 {
		t.Errorf("pending upload not counted: %d", r.StatusCode)
	}
	if code, _ := forkReq(t, e.Env, e.bob, first.ID, strings.Repeat("z", 200)); code != 413 {
		t.Errorf("fork over quota: %d", code)
	}
	if r := tusPatch(t, e.bobPhone, loc, 0, make([]byte, 300)); r.StatusCode != 204 {
		t.Errorf("the pending upload itself: %d", r.StatusCode)
	}
	// A revoked token's items still count.
	st.RevokeToken(ctx, "bob-laptop")
	if resp, _ := upload(t, e.Env, e.bobPhone, "", make([]byte, 200)); resp.StatusCode != 413 {
		t.Errorf("revoking a token freed its user's quota: %d", resp.StatusCode)
	}
}

// Tokens of one user uploading at once cannot each pass the check on the
// same remaining space.
func TestUserQuotaParallel(t *testing.T) {
	e := newTwoUsers(t)
	q := int64(1000)
	e.Instance.Store.SetUserQuota(context.Background(), "bob", &q)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 24; i++ {
		tok := []string{e.bob, e.bobPhone}[i%2]
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			upload(t, e.Env, tok, "", make([]byte, 300))
		}()
	}
	close(start)
	wg.Wait()
	if used, err := e.Instance.Store.UserUsage(context.Background(), e.bobID); err != nil || used != 900 {
		t.Fatalf("used %d of 1000 (%v), want 900", used, err)
	}
}

func TestUserDisabled(t *testing.T) {
	e := newTwoUsers(t)
	ctx := context.Background()
	it := up(t, e.Env, e.bob, "", []byte("kept\n"))
	priv := up(t, e.Env, e.bob, "?visibility=private", []byte("kept too\n"))
	if err := e.Instance.Store.DisableUser(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{e.bob, e.bobPhone} {
		if code, _ := api(t, e.Env, tok, "GET", "/api/v1/whoami", nil); code != 401 {
			t.Errorf("token of a disabled user: %d", code)
		}
		if status(t, priv.URL, tok) != 404 {
			t.Error("token of a disabled user opens a private item")
		}
	}
	if status(t, it.URL, "") != 200 {
		t.Error("link of a disabled user's item is dead")
	}
	if code, _ := api(t, e.Env, e.alice, "GET", "/api/v1/whoami", nil); code != 200 {
		t.Errorf("another user's token: %d", code)
	}
	if _, _, err := e.Instance.Store.CreateToken(ctx, e.bobID, "new", []string{"upload"}, nil); err == nil {
		t.Error("token created for a disabled user")
	}
	if err := e.Instance.Store.EnableUser(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if got := e.listIDs(t, e.bob, ""); !eq(got, ids(it, priv)) {
		t.Errorf("after enabling: %v", got)
	}
}

// The same bytes uploaded by two users are stored once; deleting one copy
// leaves the other.
func TestUsersShareBlob(t *testing.T) {
	e := newTwoUsers(t)
	a := up(t, e.Env, e.alice, "", []byte("same\n"))
	b := up(t, e.Env, e.bob, "", []byte("same\n"))
	api(t, e.Env, e.alice, "DELETE", "/api/v1/items/"+a.ID, nil)
	e.Advance(25 * 3600 * 1e9)
	e.GC()
	if _, body := get(t, b.RawURL); string(body) != "same\n" {
		t.Fatalf("bob's copy: %q", body)
	}
}

// An older version, which knows no users, can have put one user's items
// into another's collection before the database came back to this one.
func TestUsersMixedCollection(t *testing.T) {
	e := newTwoUsers(t)
	mine := up(t, e.Env, e.alice, "?title=alices&visibility=private", []byte("a\n"))
	priv := up(t, e.Env, e.bob, "?title=bobs-private&visibility=private", []byte("b\n"))
	open := up(t, e.Env, e.bob, "?title=bobs-open", []byte("c\n"))
	lost := up(t, e.Env, e.UserToken(e.bobID, "lost"), "?title=nobodys&visibility=private", []byte("d\n"))
	c := e.newCollection(t, e.alice, map[string]any{"items": []string{mine.ID}})
	db := e.Instance.Store.DB()
	for i, it := range []string{priv.ID, open.ID, lost.ID} {
		if _, err := db.Exec(`UPDATE items SET collection_id = ?, position = ? WHERE id = ?`, c.ID, i+2, it); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`UPDATE tokens SET user_id = NULL WHERE name = 'lost'`); err != nil {
		t.Fatal(err)
	}
	p := "/api/v1/collections/" + c.ID
	page := func(tok string) string { _, b := getAs(t, e.Srv.URL+"/c/"+c.ID, tok); return string(b) }
	has := func(where, body string, want ...string) {
		t.Helper()
		for _, title := range []string{"alices", "bobs-private", "bobs-open", "nobodys"} {
			if got := strings.Contains(body, title); got != strings.Contains(strings.Join(want, " "), title) {
				t.Errorf("%s: %s shown: %v", where, title, got)
			}
		}
	}
	has("page, no token", page(""), "bobs-open")
	has("page, alice", page(e.alice), "alices", "bobs-open")
	has("page, bob", page(e.bob), "bobs-private", "bobs-open")
	has("page, admin", page(e.admin), "alices", "bobs-private", "bobs-open", "nobodys")
	code, b := api(t, e.Env, e.alice, "GET", p, nil)
	if code != 200 {
		t.Fatalf("alice's collection: %d %s", code, b)
	}
	has("API, alice", string(b), "alices")
	if !strings.Contains(string(b), `"item_count":1,`) {
		t.Errorf("item_count counts other users' items: %s", b)
	}

	// She can still order what is hers, and deleting deletes only that.
	if code, b := api(t, e.Env, e.alice, "PATCH", p, map[string]any{"items": []string{mine.ID}}); code != 200 {
		t.Errorf("reorder: %d %s", code, b)
	}
	if code, b := api(t, e.Env, e.alice, "DELETE", p, nil); code != 204 {
		t.Fatalf("delete: %d %s", code, b)
	}
	if got := e.listIDs(t, e.bob, ""); !eq(got, ids(priv, open)) {
		t.Errorf("bob's items after alice deleted her collection: %v", got)
	}
	if got := e.listIDs(t, e.alice, ""); len(got) != 0 {
		t.Errorf("alice's items after deleting the collection: %v", got)
	}
}

// Requests that were let in before their user was disabled, with the body
// still on its way, store and change nothing.
func TestUserDisabledDuringRequest(t *testing.T) {
	e := newTwoUsers(t)
	ctx := context.Background()
	it := up(t, e.Env, e.bob, "?title=before", []byte("original\n"))
	coll := e.newCollection(t, e.bob, map[string]any{"title": "before"})
	const form = "--b\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.txt\"\r\n\r\none\r\n" +
		"--b\r\nContent-Disposition: form-data; name=\"file\"; filename=\"b.txt\"\r\n\r\ntwo\r\n--b--\r\n"
	client := &http.Client{Transport: &http.Transport{ExpectContinueTimeout: time.Minute}}
	for _, r := range []struct{ name, method, path, ctype, body string }{
		{"raw", "POST", "/api/v1/items", "text/plain", "late"},
		{"multipart", "POST", "/api/v1/items", "multipart/form-data; boundary=b", form},
		{"fork", "POST", "/api/v1/items/" + it.ID + "/fork", "application/json", `{"text":"late"}`},
		{"new collection", "POST", "/api/v1/collections", "application/json", `{"title":"late"}`},
		{"change", "PATCH", "/api/v1/items/" + it.ID, "application/json", `{"title":"late"}`},
		{"change collection", "PATCH", "/api/v1/collections/" + coll.ID, "application/json", `{"title":"late"}`},
	} {
		// The server asks for the body once the handler reads it, that is,
		// after it has checked the token.
		asked := false
		tctx := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{Got100Continue: func() {
			asked = true
			if err := e.Instance.Store.DisableUser(ctx, "bob"); err != nil {
				t.Error(err)
			}
		}})
		req, _ := http.NewRequestWithContext(tctx, r.method, e.Srv.URL+r.path, strings.NewReader(r.body))
		req.Header.Set("Authorization", "Bearer "+e.bob)
		req.Header.Set("Content-Type", r.ctype)
		req.Header.Set("Expect", "100-continue")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if !asked || resp.StatusCode != 401 || !strings.Contains(string(b), "its user disabled") {
			t.Errorf("%s: body asked for: %v, %d %s", r.name, asked, resp.StatusCode, b)
		}
		e.Instance.Store.EnableUser(ctx, "bob")
	}
	code, b := api(t, e.Env, e.bob, "GET", "/api/v1/collections", nil)
	if got := e.listIDs(t, e.bob, ""); !eq(got, ids(it)) || code != 200 || strings.Contains(string(b), "late") {
		t.Errorf("stored while disabled: %v %s", got, b)
	}
	if _, b := api(t, e.Env, e.bob, "GET", "/api/v1/items/"+it.ID, nil); !strings.Contains(string(b), "before") {
		t.Errorf("changed while disabled: %s", b)
	}
	e.Instance.Store.DisableUser(ctx, "bob")
	// The store itself refuses too, whatever the handler missed.
	tokID := int64(0)
	e.Instance.Store.DB().QueryRow(`SELECT id FROM tokens WHERE name = 'bob-laptop'`).Scan(&tokID)
	if err := e.Instance.Store.CreateItem(ctx, &store.Item{Kind: store.KindText, Mime: "text/plain", SHA256: strings.Repeat("0", 64), Visibility: store.Unlisted, TokenID: tokID}); !errors.Is(err, store.ErrTokenInactive) {
		t.Errorf("CreateItem for a disabled user: %v", err)
	}
	if err := e.Instance.Store.CreateCollection(ctx, &store.Collection{Visibility: store.Unlisted, TokenID: tokID}); !errors.Is(err, store.ErrTokenInactive) {
		t.Errorf("CreateCollection for a disabled user: %v", err)
	}
}
