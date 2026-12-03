// Package api exposes the store over a JSON HTTP API.
//
// Conventions:
//   - All responses are JSON. Errors are {"error": "message"} with 400 for a
//     bad request, 404 for an unknown entity or path and 405 for a wrong
//     method.
//   - Timestamps are RFC 3339 in UTC. Clients may send any offset and any
//     sub-second precision; the server keeps and emits whole seconds
//     ("2026-12-03T18:30:00Z").
//   - Numbers are kept with a fixed number of decimal places (seven for lat
//     and lon, two for the others) and come back rounded to them.
//   - Nullable fix fields are always present in responses (as null when
//     unset). In requests an absent field is the same as null, and unknown
//     fields are ignored.
//   - The API is source-agnostic: the same endpoints serve a phone, an APRS
//     station or an aircraft; only the entity's source and the metadata
//     differ.
//
// There are two routers over the one store. Handler is the API the phones
// use, on the tracker's own port: it reads and adds, and never deletes.
// WebHandler (web.go) is the web UI's, served only where the Burrow portal
// has said who is asking: the same API, and with it who that is, the map's
// configuration, how much history there is, and deleting it.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"

	"tracker/internal/store"
)

// maxBody caps request bodies; a full batch of 500 fixes is well under it.
const maxBody = 4 << 20

type Server struct {
	st      *store.Store
	version map[string]string
}

// New makes a server over the store. The version strings are what
// GET /api/version reports, together with "app": "tracker" and the store's
// server_id, which let a client make sure it is talking to the tracker it
// was set up with and not to another machine at the same address. A store
// whose server_id cannot be read is an error: a tracker that did not say
// which one it is would be refused by every phone.
func New(ctx context.Context, st *store.Store, version, date, build string) (*Server, error) {
	id, err := st.ServerID(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the server id: %w", err)
	}
	return &Server{st: st, version: map[string]string{
		"app": "tracker", "server_id": id, "version": version, "date": date, "build": build,
	}}, nil
}

// Handler returns the server's router mounted under /api/: the API the phones
// use. Each path is also registered without a method so that a wrong method
// gets a JSON 405 rather than the mux's plain-text one.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.routes(mux, "GET, PUT", false)
	return mux
}

// routes registers the API every client has. entityMethods is what a 405 on
// /api/entities/{id} says is allowed (the web UI's API adds DELETE); web says
// whether a PUT may say whose the entity is.
func (s *Server) routes(mux *http.ServeMux, entityMethods string, web bool) {
	mux.HandleFunc("GET /api/version", s.getVersion)
	mux.HandleFunc("GET /api/entities", s.listEntities)
	mux.HandleFunc("GET /api/entities/{id}", s.getEntity)
	mux.HandleFunc("PUT /api/entities/{id}", s.putEntity(web))
	mux.HandleFunc("GET /api/entities/{id}/fixes", s.listFixes)
	mux.HandleFunc("POST /api/entities/{id}/fixes", s.postFixes)
	mux.HandleFunc("/api/version", methodNotAllowed("GET"))
	mux.HandleFunc("/api/entities", methodNotAllowed("GET"))
	mux.HandleFunc("/api/entities/{id}", methodNotAllowed(entityMethods))
	mux.HandleFunc("/api/entities/{id}/fixes", methodNotAllowed("GET, POST"))
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { writeErr(w, store.ErrNotFound) })
}

func methodNotAllowed(allow string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Allow", allow)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("write response: %v", err)
	}
}

func writeErr(w http.ResponseWriter, err error) {
	var ve *store.ValidationError
	switch {
	case errors.As(err, &ve):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": ve.Msg})
	case errors.Is(err, store.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	default:
		log.Printf("internal error: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
	}
}

// decode reads a JSON body into v. Unknown fields are ignored so that a newer
// client can talk to an older server.
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	if err := dec.Decode(v); err != nil {
		return &store.ValidationError{Msg: "invalid JSON body: " + err.Error()}
	}
	return nil
}

func (s *Server) getVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.version)
}

// ---------------------------------------------------------------- entities

func (s *Server) listEntities(w http.ResponseWriter, r *http.Request) {
	es, err := s.st.ListEntities(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, es)
}

func (s *Server) getEntity(w http.ResponseWriter, r *http.Request) {
	e, err := s.st.GetEntity(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, e)
}

// putEntity creates or updates an entity. Fields absent from the body are
// left unchanged, so a client that only knows the name does not wipe an icon
// another client set; an empty icon or color clears it.
//
// Whose the entity is (owner_id: a user's id, or null for nobody's) only the
// web UI may say, where the portal has logged someone in. On the phones'
// port, which takes anyone's word, it is passed over like any field the
// server does not know.
func (s *Server) putEntity(web bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name    *string         `json:"name"`
			Source  *string         `json:"source"`
			Icon    *string         `json:"icon"`
			Color   *string         `json:"color"`
			OwnerID json.RawMessage `json:"owner_id"`
		}
		if err := decode(w, r, &in); err != nil {
			writeErr(w, err)
			return
		}
		p := store.EntityPatch{Name: in.Name, Source: in.Source, Icon: in.Icon, Color: in.Color}
		if web && in.OwnerID != nil {
			owner := store.NoOwner
			if string(in.OwnerID) != "null" {
				// A user's id: a whole number from 1 (NoOwner is not one to send).
				if err := json.Unmarshal(in.OwnerID, &owner); err != nil || owner <= 0 {
					writeErr(w, &store.ValidationError{Msg: "owner_id must be a user's id or null"})
					return
				}
			}
			p.Owner = &owner
		}
		e, err := s.st.PutEntity(r.Context(), r.PathValue("id"), p)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, e)
	}
}

// ---------------------------------------------------------------- fixes

// fixBody is the wire format of one fix in a POST batch. lat and lon are
// pointers only to tell "absent" from 0.
type fixBody struct {
	DeviceTime *string         `json:"device_time"`
	Lat        *float64        `json:"lat"`
	Lon        *float64        `json:"lon"`
	AccuracyM  *float64        `json:"accuracy_m"`
	AltitudeM  *float64        `json:"altitude_m"`
	SpeedMps   *float64        `json:"speed_mps"`
	HeadingDeg *float64        `json:"heading_deg"`
	BatteryPct *int            `json:"battery_pct"`
	Metadata   json.RawMessage `json:"metadata"`
}

func (s *Server) postFixes(w http.ResponseWriter, r *http.Request) {
	var in []fixBody
	if err := decode(w, r, &in); err != nil {
		writeErr(w, err)
		return
	}
	fixes := make([]store.NewFix, len(in))
	for i, b := range in {
		if b.Lat == nil || b.Lon == nil {
			writeErr(w, &store.ValidationError{Msg: "fix " + strconv.Itoa(i) + ": lat and lon are required"})
			return
		}
		fixes[i] = store.NewFix{
			DeviceTime: b.DeviceTime, Lat: *b.Lat, Lon: *b.Lon,
			AccuracyM: b.AccuracyM, AltitudeM: b.AltitudeM, SpeedMps: b.SpeedMps,
			HeadingDeg: b.HeadingDeg, BatteryPct: b.BatteryPct, Metadata: b.Metadata,
		}
	}
	n, latest, err := s.st.InsertFixes(r.Context(), r.PathValue("id"), fixes)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 201, map[string]any{"accepted": n, "latest": latest})
}

func (s *Server) listFixes(w http.ResponseWriter, r *http.Request) {
	var q store.FixQuery
	var err error
	vals := r.URL.Query()
	if v := strings.TrimSpace(vals.Get("from")); v != "" {
		if q.From, err = store.ParseTime(v); err != nil {
			writeErr(w, &store.ValidationError{Msg: "from must be an RFC 3339 timestamp"})
			return
		}
	}
	if v := strings.TrimSpace(vals.Get("to")); v != "" {
		if q.To, err = store.ParseTime(v); err != nil {
			writeErr(w, &store.ValidationError{Msg: "to must be an RFC 3339 timestamp"})
			return
		}
	}
	if v := strings.TrimSpace(vals.Get("limit")); v != "" {
		if q.Limit, err = strconv.Atoi(v); err != nil || q.Limit < 1 || q.Limit > store.MaxLimit {
			writeErr(w, &store.ValidationError{Msg: "limit must be an integer between 1 and " + strconv.Itoa(store.MaxLimit)})
			return
		}
	}
	fixes, err := s.st.ListFixes(r.Context(), r.PathValue("id"), q)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, fixes)
}
