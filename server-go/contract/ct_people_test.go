//go:build contract

package contract

import (
	"bytes"
	"encoding/base64"
	"os"
	"strings"
	"testing"
)

// People are markdown files under ~/.config/astra-app/people/<name>.md with a
// quoted YAML-ish frontmatter, plus optional <name>.avatar*.jpg files.

func ctPerson(t *testing.T, c *ctClient) string {
	t.Helper()
	name := uniq("ct person")
	t.Cleanup(func() { c.del("/api/people/" + esc(name)) })
	return name
}

var personShape = obj{"name": "string", "content": "string", "frontmatter": "object", "hasAvatar": "bool"}

func TestCtPeopleCRUD(t *testing.T) {
	c := newClient(t)
	name := ctPerson(t, c)

	// route: GET /api/people/:name
	r := c.get("/api/people/" + esc(name))
	if r.Status != 404 {
		t.Fatalf("GET unknown person: %d, want 404", r.Status)
	}
	assertShape(t, "404", r.Obj(), obj{"error": "Person not found"})

	// route: PUT /api/people/:name
	p := c.put("/api/people/"+esc(name), map[string]any{
		"content":     "Likes tea.\n",
		"frontmatter": map[string]any{"role": "friend", "empty": ""},
	}).Want(200).Obj()
	assertShape(t, "PUT person", p, personShape)
	if p["name"] != name || p["content"] != "Likes tea.\n" || p["hasAvatar"] != false {
		t.Fatalf("PUT person: %v", p)
	}
	// Empty frontmatter values are dropped when written.
	fm := p["frontmatter"].(map[string]any)
	if fm["role"] != "friend" || fm["empty"] != nil {
		t.Fatalf("frontmatter round trip: %v", fm)
	}

	got := c.get("/api/people/" + esc(name)).Want(200).Obj()
	if got["content"] != "Likes tea.\n" || dig(got, "frontmatter", "role") != "friend" {
		t.Fatalf("GET after PUT: %v", got)
	}

	// route: GET /api/people
	list := c.get("/api/people").Want(200).Arr()
	found := false
	for _, e := range list {
		assertShape(t, "people[]", e, personShape)
		if dig(e, "name") == name {
			found = true
		}
	}
	if !found {
		t.Fatalf("GET /api/people lacks %q", name)
	}

	// PUT replaces the whole file: no frontmatter, new content.
	p = c.put("/api/people/"+esc(name), map[string]any{"content": "Plain."}).Want(200).Obj()
	if p["content"] != "Plain." || len(p["frontmatter"].(map[string]any)) != 0 {
		t.Fatalf("PUT without frontmatter: %v", p)
	}

	// route: DELETE /api/people/:name
	assertShape(t, "DELETE", c.del("/api/people/"+esc(name)).Want(200).Obj(), obj{"success": true})
	c.get("/api/people/" + esc(name)).Want(404)
	// Deleting again is still a success (idempotent).
	c.del("/api/people/" + esc(name)).Want(200)
}

func TestCtPeopleAvatar(t *testing.T) {
	c := newClient(t)
	name := ctPerson(t, c)
	c.put("/api/people/"+esc(name), map[string]any{"content": "x"}).Want(200)

	// route: GET /api/people/:name/avatar
	r := c.get("/api/people/" + esc(name) + "/avatar")
	if r.Status != 404 {
		t.Fatalf("avatar before upload: %d, want 404", r.Status)
	}
	assertShape(t, "404", r.Obj(), obj{"error": "Avatar not found"})

	// route: POST /api/people/:name/avatar
	r = c.post("/api/people/"+esc(name)+"/avatar", map[string]any{})
	if r.Status != 400 {
		t.Fatalf("avatar upload without data: %d, want 400", r.Status)
	}
	assertShape(t, "400", r.Obj(), obj{"error": "No image data provided"})

	img := []byte("\xff\xd8\xff\xe0ct-avatar-bytes")
	dataURL := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(img)
	assertShape(t, "upload", c.post("/api/people/"+esc(name)+"/avatar", map[string]any{"data": dataURL}).Want(200).Obj(), obj{"success": true})

	r = c.get("/api/people/" + esc(name) + "/avatar").Want(200)
	if ct := r.Header.Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("avatar Content-Type %q", ct)
	}
	if !bytes.Equal(r.Body, img) {
		t.Fatalf("avatar bytes differ: %q", r.Body)
	}
	if c.get("/api/people/" + esc(name)).Want(200).Obj()["hasAvatar"] != true {
		t.Fatalf("hasAvatar false after upload")
	}

	// A bare base64 string (no data: prefix) is accepted too.
	img2 := []byte("second")
	c.post("/api/people/"+esc(name)+"/avatar", map[string]any{"data": base64.StdEncoding.EncodeToString(img2)}).Want(200)
	if b := c.get("/api/people/" + esc(name) + "/avatar").Want(200).Body; !bytes.Equal(b, img2) {
		t.Fatalf("avatar after bare base64 upload: %q", b)
	}

	// route: DELETE /api/people/:name/avatar
	assertShape(t, "delete avatar", c.del("/api/people/"+esc(name)+"/avatar").Want(200).Obj(), obj{"success": true})
	c.get("/api/people/" + esc(name) + "/avatar").Want(404)
	if c.get("/api/people/" + esc(name)).Want(200).Obj()["hasAvatar"] != false {
		t.Fatalf("hasAvatar true after delete")
	}
	// The person record survives an avatar delete.
	c.get("/api/people/" + esc(name)).Want(200)
}

func TestCtPeopleFromTeamValidation(t *testing.T) {
	c := newClient(t)
	// route: POST /api/people/from-team
	r := c.post("/api/people/from-team", map[string]any{})
	if r.Status != 400 {
		t.Fatalf("from-team without memberId: %d, want 400", r.Status)
	}
	assertShape(t, "400", r.Obj(), obj{"error": "memberId required"})
	// Not hosting and not a member: 409. (Team tests that host cover the
	// success path in ct_team_test.go.) A lazy server with no team answers
	// it without starting Node (G23).
	logf := os.Getenv("ALMA_CT_SERVER_LOG")
	wakes := func() int { b, _ := os.ReadFile(logf); return strings.Count(string(b), "[GoLazy] wake") }
	woke := wakes()
	if st := c.get("/api/team/status").Want(200).Obj(); st["mode"] == "none" {
		r = c.post("/api/people/from-team", map[string]any{"memberId": "organizer"})
		if r.Status != 409 {
			t.Fatalf("from-team outside a team: %d, want 409; %s", r.Status, r.Body)
		}
		assertShape(t, "409", r.Obj(), obj{"error": "Not in a team"})
	}
	if os.Getenv("ALMA_GO_LAZY_NODE") == "1" && os.Getenv("ALMA_CT_SERVER") == "go" && logf != "" && woke == 0 && wakes() != 0 {
		t.Errorf("lazy: from-team outside a team woke Node")
	}
}

// The :name parameter becomes a file name. Express decodes %2F, so every
// people route refuses a name that is not one path segment with 400.
func TestCtPeopleNameTraversal(t *testing.T) {
	c := newClient(t)
	for _, name := range []string{"..%2F..%2FSOUL", "..%5Cx", "%2E%2E", "a%2Fb"} {
		for _, rt := range []struct {
			method, suffix string
			body           any
		}{
			// route: GET /api/people/:name
			{"GET", "", nil},
			// route: PUT /api/people/:name
			{"PUT", "", map[string]any{"content": "x"}},
			// route: DELETE /api/people/:name
			{"DELETE", "", nil},
			// route: GET /api/people/:name/avatar
			{"GET", "/avatar", nil},
			// route: POST /api/people/:name/avatar
			{"POST", "/avatar", map[string]any{"data": "eA=="}},
			// route: DELETE /api/people/:name/avatar
			{"DELETE", "/avatar", nil},
		} {
			wantErr(t, c.do(rt.method, "/api/people/"+name+rt.suffix, rt.body), 400, "Invalid person name")
		}
	}
}
