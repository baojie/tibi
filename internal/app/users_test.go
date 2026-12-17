package app_test

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"

	"github.com/baojie/tibi/internal/app"
	"github.com/baojie/tibi/internal/backup"
	"github.com/baojie/tibi/internal/store"
	"github.com/baojie/tibi/internal/testutil"
)

func TestAdminUsers(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "server.toml")
	os.WriteFile(cfg, []byte("data_dir = \""+filepath.Join(dir, "data")+"\"\nbase_url = \"http://example.test\"\n"), 0o600)
	run := func(args ...string) (string, error) {
		var out, errb bytes.Buffer
		err := app.Admin(append(args, "--config", cfg), &out, &errb)
		return out.String(), err
	}
	ok := func(args ...string) string {
		t.Helper()
		out, err := run(args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out
	}
	bad := func(want string, args ...string) {
		t.Helper()
		if _, err := run(args...); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%v: error %v, want %q", args, err, want)
		}
	}
	// One user: --user may be left out. Two: it may not.
	ok("token", "create", "--name", "laptop")
	ok("user", "add", "bob", "--quota", "1GiB")
	bad("--user", "token", "create", "--name", "bob-phone")
	ok("token", "create", "--name", "bob-phone", "--user", "bob")
	bad("no user named", "token", "create", "--name", "x", "--user", "carol")
	bad("already exists", "user", "add", "bob")
	bad("invalid quota", "user", "add", "carol", "--quota", "lots")
	bad("user name", "user", "add", " carol")
	bad("incomplete", "user", "add")
	bad("unknown", "user", "remove", "bob")

	if out := ok("user", "list"); !strings.Contains(out, "owner") || !strings.Contains(out, "1.0 GiB") {
		t.Fatalf("user list:\n%s", out)
	}
	ok("user", "quota", "bob", "2GiB")
	if out := ok("user", "list"); !strings.Contains(out, "2.0 GiB") {
		t.Fatalf("user list:\n%s", out)
	}
	ok("user", "quota", "bob", "none")
	bad("no user named", "user", "quota", "carol", "none")
	ok("user", "disable", "bob")
	bad("no active user", "user", "disable", "bob")
	bad("disabled", "token", "create", "--name", "y", "--user", "bob")
	if out := ok("token", "list"); !strings.Contains(out, "user disabled") {
		t.Fatalf("token list:\n%s", out)
	}
	if out := ok("user", "list"); strings.Contains(out, "2.0 GiB") || !strings.Contains(out, "disabled 20") {
		t.Fatalf("user list:\n%s", out)
	}
	ok("user", "enable", "bob")
	if out := ok("stats"); !strings.Contains(out, "users:") {
		t.Fatalf("stats:\n%s", out)
	}
}

func importInto(t *testing.T, e *testutil.Env, archive []byte) (backup.ImportResult, error) {
	t.Helper()
	in := e.Instance
	return backup.Import(context.Background(), in.Store, in.Blobs, e.Cfg.SecretKeyPath(), in.Tmp, bytes.NewReader(archive))
}

func listed(t *testing.T, e *testutil.Env, tok string) string {
	t.Helper()
	return string(call(t, "GET", e.Srv.URL+"/api/v1/items", tok, nil, ""))
}

func TestExportImportUsers(t *testing.T) {
	ctx := context.Background()
	a := testutil.New(t, nil)
	bob, carol := a.User("bob"), a.User("carol")
	owner := a.Token("laptop", "upload", "read_private")
	bobTok := a.UserToken(bob, "bob-phone", "upload", "read_private")
	carolTok := a.UserToken(carol, "carol-phone")
	upload(t, a, owner, "?title=of-owner", []byte("1"))
	upload(t, a, bobTok, "?title=of-bob&visibility=private", []byte("2"))
	upload(t, a, carolTok, "?title=of-carol", []byte("3"))
	q := int64(5 << 20)
	a.Instance.Store.SetUserQuota(ctx, "bob", &q)
	a.Instance.Store.DisableUser(ctx, "carol")
	var buf bytes.Buffer
	m, err := backup.Export(ctx, a.Instance.Store, a.Instance.Blobs, "", "test", &buf)
	if err != nil || m.Users != 3 {
		t.Fatalf("export: %+v %v", m, err)
	}
	checkSplit := func(e *testutil.Env) {
		t.Helper()
		if o := listed(t, e, owner); !strings.Contains(o, "of-owner") || strings.Contains(o, "of-bob") || strings.Contains(o, "of-carol") {
			t.Errorf("owner after import: %s", o)
		}
		if b := listed(t, e, bobTok); !strings.Contains(b, "of-bob") || strings.Contains(b, "of-owner") || strings.Contains(b, "of-carol") {
			t.Errorf("bob after import: %s", b)
		}
		if _, err := e.Instance.Store.Authenticate(ctx, carolTok); err != store.ErrNotFound {
			t.Errorf("disabled user's token after import: %v", err)
		}
		if u, err := e.Instance.Store.UserByName(ctx, "bob"); err != nil || u.QuotaBytes == nil || *u.QuotaBytes != q {
			t.Errorf("bob after import: %+v %v", u, err)
		}
	}
	// Into an instance whose user IDs run differently.
	b := testutil.New(t, nil)
	b.User("dave")
	if res, err := importInto(t, b, buf.Bytes()); err != nil || res.Items != 3 {
		t.Fatalf("import: %+v %v", res, err)
	}
	checkSplit(b)

	// A token of that name under another user must not receive Bob's items.
	c := testutil.New(t, nil)
	c.Token("bob-phone", "upload", "read_private")
	if _, err := importInto(t, c, buf.Bytes()); err == nil || !strings.Contains(err.Error(), "another user") {
		t.Fatalf("import over another user's token: %v", err)
	}
	if st, _ := c.Instance.Store.Stats(ctx, 0); st.Items != 0 || st.Users != 1 {
		t.Errorf("failed import left %d items, %d users", st.Items, st.Users)
	}
}

// withoutUsers rewrites an archive into one written by 0.1.5: no
// users.jsonl, and tokens.user_id only if its database had the column.
func withoutUsers(t *testing.T, archive []byte, userID bool) []byte {
	t.Helper()
	zr, err := zstd.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	var old bytes.Buffer
	zw, _ := zstd.NewWriter(&old)
	tw := tar.NewWriter(zw)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(tr)
		switch {
		case h.Name == "users.jsonl":
			continue
		case h.Name == "tokens.jsonl" && !userID:
			var out bytes.Buffer
			for _, line := range strings.Split(strings.TrimSpace(string(body)), "\n") {
				var row map[string]any
				json.Unmarshal([]byte(line), &row)
				delete(row, "user_id")
				json.NewEncoder(&out).Encode(row)
			}
			body = out.Bytes()
		}
		h.Size = int64(len(body))
		tw.WriteHeader(h)
		tw.Write(body)
	}
	tw.Close()
	zw.Close()
	return old.Bytes()
}

// An archive from 0.1.5 has no users.jsonl and no tokens.user_id.
func TestImportBeforeUsers(t *testing.T) {
	ctx := context.Background()
	a := testutil.New(t, nil)
	laptop, phone := a.Token("laptop", "upload", "read_private"), a.Token("phone")
	upload(t, a, laptop, "?title=one", []byte("1"))
	upload(t, a, phone, "?title=two&visibility=private", []byte("2"))
	var buf bytes.Buffer
	if _, err := backup.Export(ctx, a.Instance.Store, a.Instance.Blobs, "", "test", &buf); err != nil {
		t.Fatal(err)
	}
	old := withoutUsers(t, buf.Bytes(), false)

	b := testutil.New(t, nil)
	if _, err := importInto(t, b, old); err != nil {
		t.Fatal(err)
	}
	if l := listed(t, b, laptop); !strings.Contains(l, "one") || !strings.Contains(l, "two") {
		t.Errorf("laptop after import: %s", l)
	}
	if us, _ := b.Instance.Store.ListUsers(ctx); len(us) != 1 || us[0].Items != 2 || us[0].Tokens != 2 {
		t.Errorf("users after import: %+v", us[0])
	}
}

// After a rollback 0.1.5 exports a migrated database without its users, but
// with the tokens' user_id. Nobody may end up as the initial user by that.
func TestImportAfterRollback(t *testing.T) {
	ctx := context.Background()
	export := func(e *testutil.Env) []byte {
		t.Helper()
		var buf bytes.Buffer
		if _, err := backup.Export(ctx, e.Instance.Store, e.Instance.Blobs, e.Cfg.SecretKeyPath(), "test", &buf); err != nil {
			t.Fatal(err)
		}
		return withoutUsers(t, buf.Bytes(), true)
	}
	a := testutil.New(t, nil)
	laptop := a.Token("laptop", "upload", "read_private")
	upload(t, a, laptop, "?title=of-owner&visibility=private", []byte("1"))

	// Only the initial user: nothing is lost.
	b := testutil.New(t, nil)
	if _, err := importInto(t, b, export(a)); err != nil {
		t.Fatal(err)
	}
	if l := listed(t, b, laptop); !strings.Contains(l, "of-owner") {
		t.Errorf("owner after import: %s", l)
	}

	// A token 0.1.5 created has no user: imported as such, and usable once
	// the operator says whose it is.
	newer := a.Token("made-by-0.1.5", "upload", "read_private")
	upload(t, a, newer, "?title=of-nobody&slug=mine", []byte("2"))
	if _, err := a.Instance.Store.DB().Exec(`UPDATE tokens SET user_id = NULL WHERE name = 'made-by-0.1.5'`); err != nil {
		t.Fatal(err)
	}
	c := testutil.New(t, nil)
	if res, err := importInto(t, c, export(a)); err != nil || res.TokensNoUser != 1 {
		t.Fatalf("import: %+v %v", res, err)
	}
	if _, err := c.Instance.Store.Authenticate(ctx, newer); err != store.ErrNotFound {
		t.Errorf("token without a user authenticates: %v", err)
	}
	if l := listed(t, c, laptop); strings.Contains(l, "of-nobody") {
		t.Errorf("owner got a token's items without being told: %s", l)
	}
	if err := c.Instance.Store.AssignToken(ctx, "made-by-0.1.5", c.User("bob")); err != nil {
		t.Fatal(err)
	}
	if l := listed(t, c, newer); !strings.Contains(l, "of-nobody") || strings.Contains(l, "of-owner") {
		t.Errorf("after assigning: %s", l)
	}

	// Another user's token: refused, and nothing is left behind.
	a.UserToken(a.User("bob"), "bob-phone", "upload", "read_private")
	d := testutil.New(t, nil)
	key, err := os.ReadFile(d.Cfg.SecretKeyPath())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := importInto(t, d, export(a)); err == nil || !strings.Contains(err.Error(), "bob-phone belongs to another user") {
		t.Fatalf("import of several users' tokens without the users: %v", err)
	}
	if st, _ := d.Instance.Store.Stats(ctx, 0); st.Items != 0 || st.Tokens != 0 {
		t.Errorf("refused import left %d items, %d tokens", st.Items, st.Tokens)
	}
	if now, _ := os.ReadFile(d.Cfg.SecretKeyPath()); d.BlobCount() != 0 || !bytes.Equal(now, key) {
		t.Errorf("refused import left %d blobs; share-link key kept: %v", d.BlobCount(), bytes.Equal(now, key))
	}
}

func TestAdminTokenAssign(t *testing.T) {
	e := testutil.New(t, nil)
	e.User("bob")
	lost := e.Token("lost", "upload", "delete")
	e.Token("laptop")
	upload(t, e, lost, "?title=found&slug=notes", []byte("1"))
	if _, err := e.Instance.Store.DB().Exec(`UPDATE tokens SET user_id = NULL WHERE name = 'lost'`); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "server.toml")
	os.WriteFile(cfg, []byte("data_dir = \""+e.Cfg.DataDir+"\"\nbase_url = \"http://example.test\"\n"), 0o600)
	run := func(args ...string) (string, string, error) {
		var out, errb bytes.Buffer
		err := app.Admin(append(args, "--config", cfg), &out, &errb)
		return out.String(), errb.String(), err
	}
	out, hint, err := run("token", "list")
	if err != nil || !strings.Contains(out, "(none)") || !strings.Contains(out, "unusable: no user") || !strings.Contains(hint, "token assign") {
		t.Fatalf("token list: %v\n%s%s", err, out, hint)
	}
	var log bytes.Buffer
	warn := func() string {
		log.Reset()
		if err := app.WarnTokensWithoutUser(context.Background(), e.Instance.Store, slog.New(slog.NewTextHandler(&log, nil))); err != nil {
			t.Fatal(err)
		}
		return log.String()
	}
	if w := warn(); !strings.Contains(w, "level=WARN") || !strings.Contains(w, "lost") || strings.Contains(w, "laptop") {
		t.Errorf("start-up warning: %q", w)
	}
	for want, args := range map[string][]string{
		"usage":            {"token", "assign", "lost"},
		"no user named":    {"token", "assign", "lost", "--user", "carol"},
		"without a user":   {"token", "assign", "laptop", "--user", "bob"}, // the owner's stays the owner's
		`named "nonesuch"`: {"token", "assign", "nonesuch", "--user", "bob"},
	} {
		if _, _, err := run(args...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want %q", args, err, want)
		}
	}
	if _, _, err := run("token", "assign", "lost", "--user", "bob"); err != nil {
		t.Fatal(err)
	}
	if l := listed(t, e, lost); !strings.Contains(l, "found") {
		t.Errorf("after assigning: %s", l)
	}
	if u, _ := e.Instance.Store.UserByName(context.Background(), "bob"); u == nil {
		t.Error("bob is gone")
	}
	upload(t, e, lost, "?slug=notes", []byte("2")) // the slug is its own again
	if out, hint, _ := run("token", "list"); strings.Contains(out, "(none)") || hint != "" || warn() != "" {
		t.Errorf("token list after assigning:\n%s%s", out, hint)
	}
}
