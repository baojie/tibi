package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/baojie/tibi/internal/id"
	"github.com/baojie/tibi/internal/render"
	"github.com/baojie/tibi/internal/store"
	"github.com/baojie/tibi/internal/units"
)

// handleList serves GET /api/v1/items?limit&cursor&kind&source&collection&all.
func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 20
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 100 {
			apiError(w, http.StatusBadRequest, "bad_request", "limit must be 1–100")
			return
		}
		limit = n
	}
	acc, ok := listAccess(w, r)
	if !ok {
		return
	}
	items, next, err := s.store.ListItems(r.Context(), store.ListFilter{
		Kind: q.Get("kind"), Source: q.Get("source"), Collection: q.Get("collection"), Limit: limit, Cursor: q.Get("cursor"),
		Access: acc,
	})
	if errors.Is(err, store.ErrBadCursor) {
		apiError(w, http.StatusBadRequest, "bad_request", "invalid cursor")
		return
	}
	if err != nil {
		s.internal(w, "list", err)
		return
	}
	var ids []string
	for _, it := range items {
		if it.Kind == store.KindText {
			ids = append(ids, it.ID)
		}
	}
	ex, err := s.store.Excerpts(r.Context(), ids, excerptChars)
	if err != nil {
		s.internal(w, "list", err)
		return
	}
	out := make([]ItemJSON, 0, len(items))
	for _, it := range items {
		j := s.apiItemJSON(r, it)
		j.Excerpt = ex[it.ID]
		out = append(out, j)
	}
	var nc *string
	if next != "" {
		nc = &next
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "next_cursor": nc})
}

// excerptChars is how much of a text item the list shows (a card's worth).
const excerptChars = 300

// listAccess says whose items a listing covers: the calling token's user's,
// and of the private ones all with read_private, else only those the token
// uploaded itself (a leaked upload-only token, from a phone or a browser
// extension, must not open its user's private items). all=1 lifts this for
// admin tokens; for others it answers 403 and returns false.
func listAccess(w http.ResponseWriter, r *http.Request) (store.Access, bool) {
	tok := tokenFrom(r.Context())
	if truthy(r.URL.Query().Get("all")) {
		if !tok.Has(store.ScopeAdmin) {
			apiError(w, http.StatusForbidden, "forbidden", "all=1 requires scope admin")
			return store.Access{}, false
		}
		return store.Access{All: true}, true
	}
	return store.Access{UserID: tok.UserID, Private: tok.Has(store.ScopeReadPrivate), TokenID: tok.ID}, true
}

// owns reports whether the row (an item or collection of user userID) is
// the calling token's user's. Being admin does not make it so.
func owns(tok *store.Token, userID int64) bool {
	return tok.UserID != 0 && tok.UserID == userID
}

// mayRead reports whether the token may see a row of user userID uploaded
// by token tokenID, private or not (see listAccess).
func mayRead(tok *store.Token, userID, tokenID int64) bool {
	return tok.Has(store.ScopeAdmin) || (owns(tok, userID) && (tok.Has(store.ScopeReadPrivate) || tok.ID == tokenID))
}

// canSee reports whether the calling token may use the item in the API.
func canSee(r *http.Request, it *store.Item) bool {
	tok := tokenFrom(r.Context())
	return mayRead(tok, it.UserID, it.TokenID) || (owns(tok, it.UserID) && it.Visibility != store.Private)
}

// canSeeCollection is canSee for collections.
func canSeeCollection(r *http.Request, c *store.Collection) bool {
	tok := tokenFrom(r.Context())
	return mayRead(tok, c.UserID, c.TokenID) || (owns(tok, c.UserID) && c.Visibility != store.Private)
}

// apiItem loads the live item named by the {id} path value; other users'
// items and private ones the token may not see answer 404, like ones that
// do not exist.
func (s *Server) apiItem(w http.ResponseWriter, r *http.Request) (*store.Item, bool) {
	return s.apiItemIf(w, r, canSee)
}

// apiItemIf is apiItem with another rule for who may use the item.
func (s *Server) apiItemIf(w http.ResponseWriter, r *http.Request, allowed func(*http.Request, *store.Item) bool) (*store.Item, bool) {
	itemID := r.PathValue("id")
	if !id.Valid(itemID) {
		apiError(w, http.StatusNotFound, "not_found", "no such item")
		return nil, false
	}
	it, err := s.store.GetItem(r.Context(), itemID)
	if errors.Is(err, store.ErrNotFound) {
		apiError(w, http.StatusNotFound, "not_found", "no such item")
		return nil, false
	}
	if err != nil {
		s.internal(w, "get item", err)
		return nil, false
	}
	if !allowed(r, it) {
		apiError(w, http.StatusNotFound, "not_found", "no such item")
		return nil, false
	}
	return it, true
}

func (s *Server) handleGetItem(w http.ResponseWriter, r *http.Request) {
	if it, ok := s.apiItem(w, r); ok {
		writeJSON(w, http.StatusOK, s.apiItemJSON(r, it))
	}
}

func (s *Server) handleDeleteItem(w http.ResponseWriter, r *http.Request) {
	it, ok := s.apiItem(w, r)
	if !ok {
		return
	}
	err := s.store.DeleteItem(r.Context(), it.ID)
	if errors.Is(err, store.ErrNotFound) {
		apiError(w, http.StatusNotFound, "not_found", "no such item")
		return
	}
	if err != nil {
		s.internal(w, "delete", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// patchableFields may appear in a PATCH body; content never can.
var patchableFields = map[string]bool{"title": true, "lang": true, "visibility": true, "expires": true, "slug": true}

func (s *Server) handlePatchItem(w http.ResponseWriter, r *http.Request) {
	it, ok := s.apiItem(w, r)
	if !ok {
		return
	}
	var body map[string]json.RawMessage
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil {
		apiError(w, http.StatusBadRequest, "bad_request", "body must be a JSON object")
		return
	}
	var p store.Patch
	for k, raw := range body {
		if !patchableFields[k] {
			apiError(w, http.StatusBadRequest, "bad_request", "field "+strconv.Quote(k)+" cannot be changed (content is immutable; fork instead)")
			return
		}
		var v string
		if err := json.Unmarshal(raw, &v); err != nil {
			apiError(w, http.StatusBadRequest, "bad_request", k+" must be a string")
			return
		}
		switch k {
		case "title":
			p.Title = &v
		case "lang":
			if it.Kind != store.KindText {
				apiError(w, http.StatusBadRequest, "bad_request", "lang applies to text items only")
				return
			}
			l, ok := render.ResolveLang(v)
			if !ok {
				apiError(w, http.StatusBadRequest, "bad_request", "unknown lang "+strconv.Quote(v))
				return
			}
			p.Lang = &l
		case "visibility":
			p.Visibility = &v
		case "expires":
			at, err := s.expiresAt(v)
			if err != nil {
				apiError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			// Moving the expiry earlier deletes the item sooner: that is
			// the delete scope's call, not upload's.
			if earlier(at, it.ExpiresAt) && !tokenFrom(r.Context()).Has(store.ScopeDelete) {
				apiError(w, http.StatusForbidden, "forbidden", "making an item expire sooner requires scope delete")
				return
			}
			p.ExpiresAt = &at
		case "slug":
			v = strings.ToLower(v)
			p.Slug = &v
		}
	}
	if !s.recheckToken(w, r) {
		return
	}
	updated, err := s.store.UpdateItem(r.Context(), it.ID, p)
	switch {
	case errors.Is(err, store.ErrSlugInvalid), errors.Is(err, store.ErrSlugTaken):
		apiError(w, http.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, store.ErrNotFound):
		apiError(w, http.StatusNotFound, "not_found", "no such item")
	case err != nil && strings.HasPrefix(err.Error(), "visibility"):
		apiError(w, http.StatusBadRequest, "bad_request", err.Error())
	case err != nil:
		s.internal(w, "patch", err)
	default:
		writeJSON(w, http.StatusOK, s.apiItemJSON(r, updated))
	}
}

func (s *Server) internal(w http.ResponseWriter, what string, err error) {
	s.log.Error(what, "err", err)
	apiError(w, http.StatusInternalServerError, "internal", "internal error")
}

// SearchHitJSON is an item plus the matching line of its text.
type SearchHitJSON struct {
	ItemJSON
	Snippet string `json:"snippet,omitempty"`
}

// handleSearch serves GET /api/v1/search?q&kind&limit&cursor&all.
func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 20
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 100 {
			apiError(w, http.StatusBadRequest, "bad_request", "limit must be 1–100")
			return
		}
		limit = n
	}
	query := strings.TrimSpace(q.Get("q"))
	if len(query) > 500 {
		apiError(w, http.StatusBadRequest, "bad_request", "query too long")
		return
	}
	acc, ok := listAccess(w, r)
	if !ok {
		return
	}
	hits, next, err := s.store.Search(r.Context(), store.SearchFilter{
		Query: query, Kind: q.Get("kind"), Limit: limit, Cursor: q.Get("cursor"),
		Access: acc,
	})
	switch {
	case errors.Is(err, store.ErrBadQuery), errors.Is(err, store.ErrBadCursor),
		errors.Is(err, store.ErrTermTooLong), errors.Is(err, store.ErrSearchTimeout):
		apiError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	case err != nil && strings.Contains(err.Error(), "too many"):
		apiError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	case err != nil:
		s.internal(w, "search", err)
		return
	}
	out := make([]SearchHitJSON, 0, len(hits))
	for _, h := range hits {
		out = append(out, SearchHitJSON{s.apiItemJSON(r, h.Item), h.Snippet})
	}
	var nc *string
	if next != "" {
		nc = &next
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "next_cursor": nc})
}

// maxShareTTL bounds signed share links.
const maxShareTTL = 365 * 24 * time.Hour

// handleShareLink returns a signed, time-limited URL for an item, typically
// a private one: whoever has the link can view it until it expires.
func (s *Server) handleShareLink(w http.ResponseWriter, r *http.Request) {
	it, ok := s.apiItem(w, r)
	if !ok {
		return
	}
	ttl := time.Hour
	if v := r.URL.Query().Get("ttl"); v != "" {
		d, never, err := units.ParseExpiry(v)
		if err != nil || never || d > maxShareTTL {
			apiError(w, http.StatusBadRequest, "bad_request", "ttl must be a duration such as 10m, 1h or 7d, at most 365d")
			return
		}
		ttl = d
	}
	exp := s.store.Now().Add(ttl).Unix()
	if it.ExpiresAt != nil && *it.ExpiresAt < exp {
		exp = *it.ExpiresAt // the link cannot outlive the item
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"url":        s.cfg.BaseURL + "/" + it.ID + "?" + s.signer.Query(it.ID, exp),
		"expires_at": exp,
	})
}

// earlier reports whether the new expiry (nil = never) comes before the old.
func earlier(next, prev *int64) bool {
	if next == nil {
		return false
	}
	return prev == nil || *next < *prev
}
