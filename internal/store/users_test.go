package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testdata/v0.1.5.sqlite was written by the 0.1.5 binary through its API:
// five tokens (one revoked, one with a quota, one admin), eleven items
// (private, burn-after-read, with a slug, forked, deleted, expired, …), two
// collections and an unfinished resumable upload. Token hashes are
// placeholders; tests put in hashes of secrets they make up.
func TestMigrationUsers(t *testing.T) {
	b, err := os.ReadFile("testdata/v0.1.5.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "old.db")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	secret := func(name string) string { return TokenPrefix + name + strings.Repeat("0", 32-len(name)) }
	names := []string{"laptop", "phone", "agent", "old-phone", "ops"}
	old, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if _, err := old.Exec(`UPDATE tokens SET hash = ? WHERE hash = 'fixture-' || name AND name = ?`, HashToken(secret(n)), n); err != nil {
			t.Fatal(err)
		}
	}
	// Every table as it was, except for the new column.
	dump := func(db *sql.DB) map[string]string {
		out := map[string]string{}
		for table, cols := range map[string]string{
			"tokens": "id, name, hash, scopes, quota_bytes, created_at, revoked_at", "items": itemCols,
			"collections": "*", "uploads": "*", "daily_usage": "*",
			"items_fts": "rowid, title, filename, body, cjk", "items_tri": "rowid, title, filename, body",
		} {
			rows, err := db.Query(`SELECT ` + cols + ` FROM ` + table + ` ORDER BY rowid`)
			if err != nil {
				t.Fatal(err)
			}
			cs, _ := rows.Columns()
			for rows.Next() {
				vals, ptrs := make([]sql.NullString, len(cs)), make([]any, len(cs))
				for i := range vals {
					ptrs[i] = &vals[i]
				}
				if err := rows.Scan(ptrs...); err != nil {
					t.Fatal(err)
				}
				for _, v := range vals {
					out[table] += v.String + "|"
				}
				out[table] += "\n"
			}
			rows.Close()
		}
		return out
	}
	before := dump(old)
	old.Close()
	if strings.Count(before["items"], "\n") != 11 {
		t.Fatalf("fixture: %s", before["items"])
	}

	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for table, rows := range dump(s.DB()) {
		if rows != before[table] {
			t.Errorf("%s changed by the migration:\n%s\nwas\n%s", table, rows, before[table])
		}
	}
	var broken int
	s.DB().QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&broken)
	if broken != 0 {
		t.Errorf("%d foreign key violations", broken)
	}

	ctx := context.Background()
	us, err := s.ListUsers(ctx)
	if err != nil || len(us) != 1 || us[0].Name != "owner" || us[0].ID != InitialUserID || us[0].QuotaBytes != nil || us[0].Tokens != 4 {
		t.Fatalf("users: %+v %v", us[0], err)
	}
	scopes := map[string]string{"laptop": "upload,delete,read_private", "phone": "upload", "agent": "upload", "ops": "admin"}
	for _, n := range names {
		tok, err := s.Authenticate(ctx, secret(n))
		if n == "old-phone" {
			if err != ErrNotFound {
				t.Errorf("revoked token works: %v", err)
			}
			continue
		}
		if err != nil || tok.Name != n || tok.UserID != InitialUserID || strings.Join(tok.Scopes, ",") != scopes[n] {
			t.Errorf("token %s: %+v %v", n, tok, err)
		}
		if n == "agent" && (tok.QuotaBytes == nil || *tok.QuotaBytes != 1<<20) {
			t.Error("token quota lost")
		}
	}
	// The revoked phone's item is the initial user's like all others.
	list, _, err := s.ListItems(ctx, ListFilter{Limit: 100, Access: Access{UserID: InitialUserID, Private: true}})
	if err != nil || len(list) != 9 {
		t.Fatalf("live items: %d %v", len(list), err)
	}
	cs, _, err := s.ListCollections(ctx, 100, "", Access{UserID: InitialUserID, Private: true})
	if err != nil || len(cs) != 2 {
		t.Fatalf("collections: %d %v", len(cs), err)
	}
	if n, err := s.UserPendingUploadBytes(ctx, InitialUserID, ""); err != nil || n != 10 {
		t.Errorf("pending upload: %d %v", n, err)
	}
}

// Forgetting whose listing it is shows nothing, not everything; a token
// without a user does not work.
func TestAccessFailsClosed(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	secret, tok, err := s.CreateToken(ctx, InitialUserID, "a", []string{ScopeUpload}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateItem(ctx, &Item{Kind: KindText, Mime: "text/plain", Ext: "txt", SHA256: "aa", Title: "walrus", TokenID: tok.ID}); err != nil {
		t.Fatal(err)
	}
	if l, _, err := s.ListItems(ctx, ListFilter{}); err != nil || len(l) != 0 {
		t.Errorf("list without access: %d %v", len(l), err)
	}
	if h, _, err := s.Search(ctx, SearchFilter{Query: "walrus"}); err != nil || len(h) != 0 {
		t.Errorf("search without access: %d %v", len(h), err)
	}
	if _, _, err := s.CreateToken(ctx, 42, "b", []string{ScopeUpload}, nil); err == nil {
		t.Error("token for a user that does not exist")
	}
	if _, err := s.DB().Exec(`UPDATE tokens SET user_id = NULL`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, secret); err != ErrNotFound {
		t.Errorf("token without a user: %v", err)
	}
}
