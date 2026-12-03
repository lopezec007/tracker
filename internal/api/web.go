package api

// The web UI's API: everything the phones have (api.go), and what only a
// person at a browser gets.
//
//	GET    /api/me                {"user": {"id", "name", "color", "is_admin"}}
//	GET    /api/users             [{"id", "name", "color", "is_virtual"}]: the portal's users
//	PUT    /api/entities/{id}     as the phones', and "owner_id": whose the entity is (a user's id, or null)
//	GET    /api/config            {"tile_url", "tile_max_zoom"}: the map's tiles
//	GET    /api/stats             {"entities": [{"id", "fixes", "first_received_at", "last_received_at"}]}
//	DELETE /api/entities/{id}     the entity and every fix of it; {"deleted": fixes}
//	POST   /api/fixes/delete      {"entity_id"?, "ids"?, "from"?, "to"?, "all"?, "dry_run"?} -> {"deleted": n}
//
// It is served only behind app.Guard (main.go): on the unix socket the
// Burrow portal reaches the tracker on, where the portal has logged the
// person in and says who it is, or in development as one named user. The
// tracker does not log anyone in itself and has no users of its own:
// everyone who can log in to the portal sees every entity and can delete
// any of it, as in the portal's other apps (an entity's owner says whose it
// is, and decides nothing). The phones' port has none of
// this, so nothing there can delete.
//
// Who is asking: the portal passes on a user id, and the users are in the
// portal's Core schema of the database, of which the tracker may read the
// names and colours. /api/me answers with that user, as every app behind
// the portal does; in development it is the user -dev-user named.

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/lopezec007/burrow/app"
	"github.com/lopezec007/burrow/core"

	"tracker/internal/store"
)

// Web is what the web UI's API needs to know beyond the store.
type Web struct {
	// TileURL is the map's tile template, e.g.
	// "https://tile.openstreetmap.org/{z}/{x}/{y}.png".
	TileURL string
	// TileMaxZoom is the deepest zoom the tile server has tiles for.
	TileMaxZoom int
}

// WebHandler returns the web UI's router mounted under /api/. It expects to
// be wrapped in app.Guard: every request but /api/version has an identity.
func (s *Server) WebHandler(web Web) http.Handler {
	mux := http.NewServeMux()
	s.routes(mux, "GET, PUT, DELETE", true)
	mux.HandleFunc("GET /api/me", s.getMe)
	mux.HandleFunc("GET /api/users", s.getUsers)
	mux.HandleFunc("GET /api/config", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"tile_url": web.TileURL, "tile_max_zoom": web.TileMaxZoom})
	})
	mux.HandleFunc("GET /api/stats", s.getStats)
	mux.HandleFunc("DELETE /api/entities/{id}", s.deleteEntity)
	mux.HandleFunc("POST /api/fixes/delete", s.deleteFixes)
	mux.HandleFunc("/api/me", methodNotAllowed("GET"))
	mux.HandleFunc("/api/users", methodNotAllowed("GET"))
	mux.HandleFunc("/api/config", methodNotAllowed("GET"))
	mux.HandleFunc("/api/stats", methodNotAllowed("GET"))
	mux.HandleFunc("/api/fixes/delete", methodNotAllowed("POST"))
	return personOnly(mux)
}

// personOnly refuses a request made with an API token (403): the web UI's
// API is for people. The portal passes no tokens on to the tracker anyway
// (its registry entry has no TOKEN_PATHS); this does not depend on that.
// The version is anyone's to read, and /api/me says for itself that a token
// is no one.
func personOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := app.From(r.Context())
		if ok && id.Auth == app.AuthToken && r.URL.Path != "/api/version" && r.URL.Path != "/api/me" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "the tracker's web API takes no API tokens"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// getMe answers with the logged-in user as the title bar needs them. An API
// token is a program, not a person: 401, as for no one at all.
func (s *Server) getMe(w http.ResponseWriter, r *http.Request) {
	id, _ := app.From(r.Context())
	if id.UserID == 0 {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not logged in"})
		return
	}
	u, err := core.UserByID(r.Context(), s.st.Pool, id.UserID)
	if errors.Is(err, core.ErrNoUser) {
		// Deleted in the portal since the request was let in.
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not logged in"})
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"user": map[string]any{
		"id": u.ID, "name": u.Name, "color": u.Color, "is_admin": u.IsAdmin,
	}})
}

// getUsers lists the portal's users, by name: who an entity can belong to.
// Virtual users (owners that are not people) are among them.
func (s *Server) getUsers(w http.ResponseWriter, r *http.Request) {
	users, err := core.Users(r.Context(), s.st.Pool)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]map[string]any, 0, len(users))
	for _, u := range users {
		out = append(out, map[string]any{"id": u.ID, "name": u.Name, "color": u.Color, "is_virtual": u.IsVirtual})
	}
	writeJSON(w, 200, out)
}

func (s *Server) getStats(w http.ResponseWriter, r *http.Request) {
	st, err := s.st.Stats(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"entities": st})
}

func (s *Server) deleteEntity(w http.ResponseWriter, r *http.Request) {
	n, err := s.st.DeleteEntity(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	logDelete(r, "entity %s and its %d fixes", r.PathValue("id"), n)
	writeJSON(w, 200, map[string]any{"deleted": n})
}

// deleteFixes deletes the fixes the body selects (store.FixSelector): those
// of entity_id (of every entity without one) that are among ids, when ids
// are given, and were received from `from` (inclusive) to `to` (exclusive),
// when those are given. A body that selects by none of these must say
// "all": true. With "dry_run": true nothing is deleted and "deleted" is how
// many fixes would have been.
func (s *Server) deleteFixes(w http.ResponseWriter, r *http.Request) {
	var in struct {
		EntityID string  `json:"entity_id"`
		IDs      []int64 `json:"ids"`
		From     string  `json:"from"`
		To       string  `json:"to"`
		All      bool    `json:"all"`
		DryRun   bool    `json:"dry_run"`
	}
	if err := decode(w, r, &in); err != nil {
		writeErr(w, err)
		return
	}
	sel := store.FixSelector{EntityID: in.EntityID, IDs: in.IDs, All: in.All}
	var err error
	if v := strings.TrimSpace(in.From); v != "" {
		if sel.From, err = store.ParseTime(v); err != nil {
			writeErr(w, &store.ValidationError{Msg: "from must be an RFC 3339 timestamp"})
			return
		}
	}
	if v := strings.TrimSpace(in.To); v != "" {
		if sel.To, err = store.ParseTime(v); err != nil {
			writeErr(w, &store.ValidationError{Msg: "to must be an RFC 3339 timestamp"})
			return
		}
	}
	var n int64
	if in.DryRun {
		n, err = s.st.CountFixes(r.Context(), sel)
	} else {
		n, err = s.st.DeleteFixes(r.Context(), sel)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	if !in.DryRun {
		of := "every entity"
		if in.EntityID != "" {
			of = "entity " + in.EntityID
		}
		logDelete(r, "%d fixes of %s (ids: %d, from %q, to %q, all: %v)", n, of, len(in.IDs), in.From, in.To, in.All)
	}
	writeJSON(w, 200, map[string]any{"deleted": n})
}

// logDelete records a delete in the service's log with who asked for it:
// the portal's user id (a name can change; the id is who it was).
func logDelete(r *http.Request, format string, a ...any) {
	who := "someone"
	if id, ok := app.From(r.Context()); ok {
		who = fmt.Sprintf("user %d (%s)", id.UserID, id.Auth)
	}
	log.Printf("deleted by %s: %s", who, fmt.Sprintf(format, a...))
}
