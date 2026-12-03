package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lopezec007/burrow/app"

	"tracker/internal/testdb"
)

// setupWeb serves both routers over one store, as main.go does: the phones'
// API as it is, and the web UI's behind the guard. The portal's Core schema
// has one user, Robin, whose id is returned as the portal would pass it on.
// With dev set the guard takes every request to be Robin's (-dev-user);
// without, it reads the portal's headers.
func setupWeb(t *testing.T, dev bool) (phones, web *httptest.Server, robin string) {
	t.Helper()
	s := newServer(t, "0.3.0", "2026-12-03")
	id := testdb.AddUser(t, pool, "Robin")
	guard, cfg := app.Guard{}, Web{TileURL: "https://tiles.example/{z}/{x}/{y}.png", TileMaxZoom: 19}
	if dev {
		guard.DevUser = id
	}
	phones = httptest.NewServer(s.Handler())
	web = httptest.NewServer(guard.Wrap(s.WebHandler(cfg)))
	t.Cleanup(phones.Close)
	t.Cleanup(web.Close)
	return phones, web, strconv.FormatInt(id, 10)
}

// as sends a request with the headers the portal would add for a logged-in
// user (user > 0) or an API token (token != ""), or with none.
func as(t *testing.T, srv *httptest.Server, user, token, method, path, body string, out any) int {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	switch {
	case user != "":
		req.Header.Set(app.HeaderAuth, app.AuthSession)
		req.Header.Set(app.HeaderUser, user)
	case token != "":
		req.Header.Set(app.HeaderAuth, app.AuthToken)
		req.Header.Set(app.HeaderToken, token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("%s %s: Content-Type %q", method, path, ct)
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("decode %s %s: %v", method, path, err)
		}
	}
	return resp.StatusCode
}

// seed makes entity id with three fixes through the phones' API, received a
// minute apart (spread) after everything seeded before, and returns their
// receive times.
func seed(t *testing.T, phones *httptest.Server, id string) []string {
	t.Helper()
	if c, body := call(t, phones, "PUT", "/api/entities/"+id, map[string]any{"name": strings.ToUpper(id)}, nil); c != 200 {
		t.Fatalf("put %s: %d %s", id, c, body)
	}
	for i := 0; i < 3; i++ {
		if c, body := call(t, phones, "POST", "/api/entities/"+id+"/fixes", []map[string]any{{"lat": i, "lon": 0}}, nil); c != 201 {
			t.Fatalf("post to %s: %d %s", id, c, body)
		}
	}
	return spread(t, phones, id)
}

func fixIDs(t *testing.T, srv *httptest.Server, id string) []int64 {
	t.Helper()
	var fixes []struct {
		ID int64 `json:"id"`
	}
	if c, body := call(t, srv, "GET", "/api/entities/"+id+"/fixes", nil, &fixes); c != 200 {
		t.Fatalf("fixes of %s: %d %s", id, c, body)
	}
	out := make([]int64, len(fixes))
	for i, f := range fixes {
		out[i] = f.ID
	}
	return out
}

// The phones' port reads and adds; it must not be a way to delete, nor to
// see what only the web UI has.
func TestPhonesAPICannotDelete(t *testing.T) {
	phones, _, _ := setupWeb(t, true)
	seed(t, phones, "p")
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"DELETE", "/api/entities/p", 405},
		{"DELETE", "/api/entities/p/fixes", 405},
		{"POST", "/api/fixes/delete", 404},
		{"GET", "/api/stats", 404},
		{"GET", "/api/me", 404},
		{"GET", "/api/config", 404},
	} {
		if c, body := call(t, phones, tc.method, tc.path, map[string]any{"entity_id": "p", "all": true}, nil); c != tc.want {
			t.Errorf("%s %s on the phones' port: %d %s, want %d", tc.method, tc.path, c, body, tc.want)
		}
	}
	if got := fixIDs(t, phones, "p"); len(got) != 3 {
		t.Fatalf("fixes after the refused deletes: %v", got)
	}
}

// Behind the portal a request is someone's or it is refused: the guard reads
// the portal's headers.
func TestWebNeedsAnIdentity(t *testing.T) {
	phones, web, robin := setupWeb(t, false)
	seed(t, phones, "p")

	var e map[string]string
	for _, path := range []string{"/api/me", "/api/entities", "/api/stats", "/api/config"} {
		if c := as(t, web, "", "", "GET", path, "", &e); c != 401 || e["error"] != "not logged in" {
			t.Errorf("GET %s from no one: %d %v", path, c, e)
		}
	}
	if c := as(t, web, "", "", "POST", "/api/fixes/delete", `{"entity_id":"p","all":true}`, nil); c != 401 {
		t.Errorf("delete from no one: %d", c)
	}
	if c := as(t, web, "", "", "DELETE", "/api/entities/p", "", nil); c != 401 {
		t.Errorf("delete entity from no one: %d", c)
	}
	if got := fixIDs(t, phones, "p"); len(got) != 3 {
		t.Fatalf("fixes after the refused deletes: %v", got)
	}
	// The version is public: the portal asks for it over the socket to see that the app is up.
	var v map[string]string
	if c := as(t, web, "", "", "GET", "/api/version", "", &v); c != 200 || v["app"] != "tracker" || v["version"] != "0.3.0" {
		t.Fatalf("version from no one: %d %v", c, v)
	}

	// A logged-in user is told who they are: the portal's id, and the name,
	// colour and admin flag the portal's Core schema has for it.
	if _, err := pool.Exec(ctx, `UPDATE Users SET Color = '#59a14f', Is_Admin = true WHERE ID = $1`, robin); err != nil {
		t.Fatal(err)
	}
	var me struct {
		User struct {
			ID      int64   `json:"id"`
			Name    string  `json:"name"`
			Color   *string `json:"color"`
			IsAdmin bool    `json:"is_admin"`
		} `json:"user"`
	}
	if c := as(t, web, robin, "", "GET", "/api/me", "", &me); c != 200 || strconv.FormatInt(me.User.ID, 10) != robin ||
		me.User.Name != "Robin" || me.User.Color == nil || *me.User.Color != "#59a14f" || !me.User.IsAdmin {
		t.Fatalf("me as Robin: %d %+v", c, me)
	}
	// A user the portal no longer has (deleted since the request was let in) is no one.
	if c := as(t, web, "9999", "", "GET", "/api/me", "", &e); c != 401 {
		t.Errorf("me as a user who is gone: %d %v", c, e)
	}
	var cfg map[string]any
	if c := as(t, web, robin, "", "GET", "/api/config", "", &cfg); c != 200 || cfg["tile_url"] != "https://tiles.example/{z}/{x}/{y}.png" || cfg["tile_max_zoom"].(float64) != 19 {
		t.Fatalf("config: %d %v", c, cfg)
	}

	// An API token is a program, not a person: no one on /api/me, refused elsewhere, also for deleting.
	if c := as(t, web, "", "magpie", "GET", "/api/me", "", &e); c != 401 {
		t.Errorf("me with a token: %d", c)
	}
	if c := as(t, web, "", "magpie", "GET", "/api/entities", "", &e); c != 403 {
		t.Errorf("entities with a token: %d %v", c, e)
	}
	if c := as(t, web, "", "magpie", "DELETE", "/api/entities/p", "", &e); c != 403 {
		t.Errorf("delete with a token: %d %v", c, e)
	}
	if c := as(t, web, "", "magpie", "GET", "/api/version", "", nil); c != 200 {
		t.Errorf("version with a token: %d", c)
	}
	if got := fixIDs(t, phones, "p"); len(got) != 3 {
		t.Fatalf("fixes after the token's attempts: %v", got)
	}

	// And the logged-in user can delete.
	var del struct {
		Deleted int64 `json:"deleted"`
	}
	if c := as(t, web, robin, "", "DELETE", "/api/entities/p", "", &del); c != 200 || del.Deleted != 3 {
		t.Fatalf("delete as Robin: %d %+v", c, del)
	}
	if c, _ := call(t, phones, "GET", "/api/entities/p", nil, nil); c != 404 {
		t.Fatalf("p after its delete, on the phones' port: %d", c)
	}
}

func TestWebDevUser(t *testing.T) {
	_, web, robin := setupWeb(t, true)
	var me struct {
		User map[string]any `json:"user"`
	}
	if c, body := call(t, web, "GET", "/api/me", nil, &me); c != 200 || strconv.Itoa(int(me.User["id"].(float64))) != robin || me.User["name"] != "Robin" || me.User["is_admin"] != false {
		t.Fatalf("me: %d %s", c, body)
	}
	if _, ok := me.User["color"]; !ok {
		t.Fatalf("me has no color field: %v", me.User)
	}
}

func TestWebHasThePhonesAPIToo(t *testing.T) {
	_, web, _ := setupWeb(t, true)
	if c, body := call(t, web, "PUT", "/api/entities/w", map[string]any{"name": "W"}, nil); c != 200 {
		t.Fatalf("put: %d %s", c, body)
	}
	if c, body := call(t, web, "POST", "/api/entities/w/fixes", []map[string]any{{"lat": 1, "lon": 2}}, nil); c != 201 {
		t.Fatalf("post: %d %s", c, body)
	}
	var es []map[string]any
	if c, _ := call(t, web, "GET", "/api/entities", nil, &es); c != 200 || len(es) != 1 || es[0]["latest"] == nil {
		t.Fatalf("entities: %d %v", c, es)
	}
	if c, body := call(t, web, "PATCH", "/api/entities/w", nil, nil); c != 405 {
		t.Fatalf("wrong method: %d %s", c, body)
	}
	if c, body := call(t, web, "GET", "/api/fixes/delete", nil, nil); c != 405 {
		t.Fatalf("GET of the delete endpoint: %d %s", c, body)
	}
	if c, body := call(t, web, "GET", "/api/nothing", nil, nil); c != 404 {
		t.Fatalf("unknown path: %d %s", c, body)
	}
}

// A phone signed in through the Burrow app is a session like a browser's
// (the portal turns its token into the same two headers): it reports and
// reads under the portal as that user, and can say that its entity is theirs.
func TestWebIsThePhonesWayInToo(t *testing.T) {
	phones, web, robin := setupWeb(t, false)
	robinID, _ := strconv.ParseInt(robin, 10, 64)

	// Nobody: nothing but the version, which says which tracker this is.
	if c, body := call(t, web, "PUT", "/api/entities/ph", map[string]any{"name": "Phone", "source": "phone"}, nil); c != 401 {
		t.Fatalf("a PUT from nobody: %d %s", c, body)
	}
	var v map[string]any
	if c := as(t, web, robin, "", "GET", "/api/version", "", &v); c != 200 || v["app"] != "tracker" || v["server_id"] == "" {
		t.Fatalf("version: %d %v", c, v)
	}

	// The app's sync, as Robin: the entity, whose it is, the fixes.
	var e map[string]any
	if c := as(t, web, robin, "", "PUT", "/api/entities/ph", `{"name":"Phone","source":"phone"}`, &e); c != 200 || e["owner_id"] != nil {
		t.Fatalf("put: %d %v", c, e)
	}
	if c := as(t, web, robin, "", "PUT", "/api/entities/ph", `{"owner_id":`+robin+`}`, &e); c != 200 || e["owner_id"] != float64(robinID) || e["name"] != "Phone" {
		t.Fatalf("claim: %d %v", c, e)
	}
	var posted map[string]any
	if c := as(t, web, robin, "", "POST", "/api/entities/ph/fixes", `[{"lat":45.5,"lon":-73.6,"device_time":"2026-12-03T18:00:00Z"}]`, &posted); c != 201 || posted["accepted"] != float64(1) {
		t.Fatalf("post: %d %v", c, posted)
	}
	// The same store as the phones' own port: what came in here is there.
	var es []map[string]any
	if c, _ := call(t, phones, "GET", "/api/entities", nil, &es); c != 200 || len(es) != 1 || es[0]["latest"] == nil || es[0]["owner_id"] != float64(robinID) {
		t.Fatalf("the phones' port: %d %v", c, es)
	}
	var fixes []map[string]any
	if c := as(t, web, robin, "", "GET", "/api/entities/ph/fixes?limit=10", "", &fixes); c != 200 || len(fixes) != 1 {
		t.Fatalf("fixes: %d %v", c, fixes)
	}
}

func TestWebStats(t *testing.T) {
	phones, web, _ := setupWeb(t, true)
	stamps := seed(t, phones, "p")
	call(t, phones, "PUT", "/api/entities/empty", map[string]any{"name": "Empty"}, nil)
	var st struct {
		Entities []struct {
			ID    string  `json:"id"`
			Fixes int64   `json:"fixes"`
			First *string `json:"first_received_at"`
			Last  *string `json:"last_received_at"`
		} `json:"entities"`
	}
	if c, body := call(t, web, "GET", "/api/stats", nil, &st); c != 200 || len(st.Entities) != 2 {
		t.Fatalf("stats: %d %s", c, body)
	}
	if e := st.Entities[0]; e.ID != "empty" || e.Fixes != 0 || e.First != nil || e.Last != nil {
		t.Fatalf("the entity without fixes: %+v", e)
	}
	if e := st.Entities[1]; e.ID != "p" || e.Fixes != 3 || *e.First != stamps[0] || *e.Last != stamps[2] {
		t.Fatalf("p: %+v, want %v", e, stamps)
	}
}

func TestWebDeleteFixes(t *testing.T) {
	phones, web, _ := setupWeb(t, true)
	sp := seed(t, phones, "p")
	seed(t, phones, "q")
	p := fixIDs(t, phones, "p")
	var res struct {
		Deleted int64 `json:"deleted"`
	}
	del := func(body map[string]any) (int, string) {
		t.Helper()
		res.Deleted = -1
		return call(t, web, "POST", "/api/fixes/delete", body, &res)
	}

	// A dry run counts and deletes nothing.
	if c, body := del(map[string]any{"entity_id": "p", "ids": []int64{p[0], p[1]}, "dry_run": true}); c != 200 || res.Deleted != 2 {
		t.Fatalf("dry run: %d %s", c, body)
	}
	if got := fixIDs(t, phones, "p"); len(got) != 3 {
		t.Fatalf("after the dry run: %v", got)
	}
	// By id.
	if c, body := del(map[string]any{"entity_id": "p", "ids": []int64{p[0]}}); c != 200 || res.Deleted != 1 {
		t.Fatalf("by id: %d %s", c, body)
	}
	// By range: to is exclusive, so the newest stays; an offset is taken in UTC.
	t2, _ := time.Parse(time.RFC3339Nano, sp[2])
	if c, body := del(map[string]any{"entity_id": "p", "to": t2.In(time.FixedZone("x", 5*3600)).Format(time.RFC3339Nano)}); c != 200 || res.Deleted != 1 {
		t.Fatalf("by range: %d %s", c, body)
	}
	if got := fixIDs(t, phones, "p"); len(got) != 1 || got[0] != p[2] {
		t.Fatalf("p after: %v", got)
	}
	// The entity's latest is what is left.
	var e struct {
		Latest *struct {
			ID int64 `json:"id"`
		} `json:"latest"`
	}
	if c, _ := call(t, phones, "GET", "/api/entities/p", nil, &e); c != 200 || e.Latest == nil || e.Latest.ID != p[2] {
		t.Fatalf("latest: %+v", e)
	}

	// What is refused, and that nothing went.
	for name, tc := range map[string]struct {
		body any
		want int
	}{
		"nothing selected":    {map[string]any{}, 400},
		"an entity alone":     {map[string]any{"entity_id": "q"}, 400},
		"a bad time":          {map[string]any{"entity_id": "q", "from": "yesterday"}, 400},
		"a bad time, to":      {map[string]any{"entity_id": "q", "to": "2026-13-01"}, 400},
		"backwards":           {map[string]any{"from": "2026-02-01T00:00:00Z", "to": "2026-01-01T00:00:00Z"}, 400},
		"not JSON":            {"all of it", 400},
		"ids of another kind": {map[string]any{"ids": []string{"1"}}, 400},
		"an unknown entity":   {map[string]any{"entity_id": "nobody", "all": true}, 404},
	} {
		if c, body := call(t, web, "POST", "/api/fixes/delete", tc.body, nil); c != tc.want {
			t.Errorf("%s: %d %s, want %d", name, c, body, tc.want)
		}
	}
	if got := fixIDs(t, phones, "q"); len(got) != 3 {
		t.Fatalf("q after the refused deletes: %v", got)
	}

	// All of one entity's, said outright; the entity stays.
	if c, body := del(map[string]any{"entity_id": "q", "all": true}); c != 200 || res.Deleted != 3 {
		t.Fatalf("all of q: %d %s", c, body)
	}
	if c, _ := call(t, phones, "GET", "/api/entities/q", nil, &e); c != 200 || e.Latest != nil {
		t.Fatalf("q after: %d %+v", c, e)
	}
	// Every entity's.
	if c, body := del(map[string]any{"all": true}); c != 200 || res.Deleted != 1 {
		t.Fatalf("all of everyone: %d %s", c, body)
	}
}

func TestWebDeleteEntity(t *testing.T) {
	phones, web, _ := setupWeb(t, true)
	seed(t, phones, "p")
	seed(t, phones, "q")
	var res struct {
		Deleted int64 `json:"deleted"`
	}
	if c, body := call(t, web, "DELETE", "/api/entities/p", nil, &res); c != 200 || res.Deleted != 3 {
		t.Fatalf("delete: %d %s", c, body)
	}
	if c, _ := call(t, web, "DELETE", "/api/entities/p", nil, nil); c != 404 {
		t.Fatalf("delete again: %d", c)
	}
	var es []map[string]any
	if c, _ := call(t, phones, "GET", "/api/entities", nil, &es); c != 200 || len(es) != 1 || es[0]["id"] != "q" {
		t.Fatalf("entities after: %v", es)
	}
	// The phone reports again: its fixes are refused until it has made its
	// entity again (the app does that on a 404), and then it starts afresh.
	if c, _ := call(t, phones, "POST", "/api/entities/p/fixes", []map[string]any{{"lat": 1, "lon": 1}}, nil); c != 404 {
		t.Fatalf("a fix for the deleted entity: %d", c)
	}
	seed(t, phones, "p")
	if got := fixIDs(t, web, "p"); len(got) != 3 {
		t.Fatalf("p after coming back: %v", got)
	}
}

// Whose an entity is: said in the web UI, from the portal's users; the
// phones' port shows it and cannot say it.
func TestWebEntityOwner(t *testing.T) {
	phones, web, robin := setupWeb(t, true)
	joint := testdb.AddUser(t, pool, "Joint")
	if _, err := pool.Exec(ctx, `UPDATE Users SET Is_Virtual = true, Color = '#59a14f' WHERE ID = $1`, joint); err != nil {
		t.Fatal(err)
	}
	robinID, _ := strconv.ParseInt(robin, 10, 64)

	// The portal's users, by name: who there is to choose from.
	var users []map[string]any
	if c := as(t, web, robin, "", "GET", "/api/users", "", &users); c != 200 || len(users) != 2 {
		t.Fatalf("users: %d %v", c, users)
	}
	if u := users[0]; u["name"] != "Joint" || u["id"] != float64(joint) || u["color"] != "#59a14f" || u["is_virtual"] != true || len(u) != 4 {
		t.Errorf("the virtual user: %v", u)
	}
	if u := users[1]; u["name"] != "Robin" || u["id"] != float64(robinID) || u["color"] != nil || u["is_virtual"] != false {
		t.Errorf("Robin: %v", u)
	}
	if c, body := call(t, phones, "GET", "/api/users", nil, nil); c != 404 {
		t.Errorf("the users on the phones' port: %d %s", c, body)
	}
	if c, body := call(t, web, "POST", "/api/users", nil, nil); c != 405 {
		t.Errorf("POST of the users: %d %s", c, body)
	}

	// A phone makes its entity; on its port owner_id is passed over, as any
	// field the server does not know.
	var e map[string]any
	if c, body := call(t, phones, "PUT", "/api/entities/p", map[string]any{"name": "Phone", "owner_id": robinID}, &e); c != 200 || e["owner_id"] != nil {
		t.Fatalf("a phone's PUT with an owner: %d %s", c, body)
	}
	if _, ok := e["owner_id"]; !ok {
		t.Error("owner_id is not in the entity (it is null when nobody's, never absent)")
	}

	// In the web UI it is said, and both ports show it.
	if c, body := call(t, web, "PUT", "/api/entities/p", map[string]any{"owner_id": robinID}, &e); c != 200 || e["owner_id"] != float64(robinID) || e["name"] != "Phone" {
		t.Fatalf("give it to Robin: %d %s", c, body)
	}
	var es []map[string]any
	if c, _ := call(t, phones, "GET", "/api/entities", nil, &es); c != 200 || es[0]["owner_id"] != float64(robinID) {
		t.Fatalf("the phones' list: %d %v", c, es)
	}
	// A PUT without it leaves it; a phone cannot take it away either.
	call(t, web, "PUT", "/api/entities/p", map[string]any{"name": "Robin's"}, &e)
	if e["owner_id"] != float64(robinID) {
		t.Errorf("after a rename in the web UI: %v", e)
	}
	call(t, phones, "PUT", "/api/entities/p", `{"name":"Robin's","owner_id":null}`, &e)
	if e["owner_id"] != float64(robinID) {
		t.Errorf("after a phone's PUT with a null owner: %v", e)
	}
	// A virtual user owns like any other; null makes it nobody's.
	if c, body := call(t, web, "PUT", "/api/entities/p", map[string]any{"owner_id": joint}, &e); c != 200 || e["owner_id"] != float64(joint) {
		t.Fatalf("give it to the virtual user: %d %s", c, body)
	}
	if c, body := call(t, web, "PUT", "/api/entities/p", `{"owner_id":null}`, &e); c != 200 || e["owner_id"] != nil {
		t.Fatalf("make it nobody's: %d %s", c, body)
	}

	// What is no user's id is refused, and says what is wrong.
	call(t, web, "PUT", "/api/entities/p", map[string]any{"owner_id": robinID}, nil)
	for _, bad := range []string{`9999`, `0`, `-1`, `1.5`, `"1"`, `true`, `[1]`, `{}`, `99999999999999999999`} {
		c, body := call(t, web, "PUT", "/api/entities/p", `{"owner_id":`+bad+`}`, nil)
		if c != 400 || !strings.Contains(body, "owner_id") {
			t.Errorf("owner_id %s: %d %s", bad, c, body)
		}
	}
	call(t, web, "GET", "/api/entities/p", nil, &e)
	if e["owner_id"] != float64(robinID) {
		t.Errorf("after the refusals: %v", e)
	}
}
