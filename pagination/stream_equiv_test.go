package pagination

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/nicolasbonnici/gorest/serializer"
)

// The streamed collection must decode identically to what v0.7 produced:
// per-item SerializeWithExpand, decoded to a map, the whole HydraCollection
// re-marshaled. referenceFormatItems is that algorithm, kept here as the
// oracle.

func referenceFormatItems(items interface{}, path string, format string, expand []string) interface{} {
	val := reflect.ValueOf(items)
	if val.Kind() != reflect.Slice {
		return items
	}
	s := serializer.GetSerializer(format)
	formatted := make([]interface{}, val.Len())
	for i := 0; i < val.Len(); i++ {
		item := val.Index(i).Interface()
		var m map[string]interface{}
		if format == "jsonld" {
			b, _ := s.SerializeWithExpand(item, path, expand)
			_ = json.Unmarshal(b, &m)
			delete(m, "@context")
		} else {
			b, _ := json.Marshal(item)
			_ = json.Unmarshal(b, &m)
		}
		formatted[i] = m
	}
	return formatted
}

type streamNested struct {
	City string `json:"city"`
}

type streamRow struct {
	ID        uuid.UUID     `json:"id"`
	OwnerID   string        `json:"owner_id"`
	EmptyFKId string        `json:"emptyFKId"` // empty string FK: fast path declines per item
	Name      string        `json:"name"`
	Note      string        `json:"note,omitempty"`
	Weird     string        `json:"weird"`
	Views     int64         `json:"views"`
	Ratio     float64       `json:"ratio"`
	Active    bool          `json:"active"`
	Address   streamNested  `json:"address"`
	Optional  *streamNested `json:"optional"`
	Tags      []string      `json:"tags"`
	CreatedAt time.Time     `json:"created_at"`
}

func rows(n int) []streamRow {
	out := make([]streamRow, n)
	base := time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC)
	for i := range out {
		out[i] = streamRow{
			ID:        uuid.MustParse(fmt.Sprintf("00000000-0000-0000-0000-%012d", i+1)),
			OwnerID:   fmt.Sprintf("u%d", i),
			Name:      fmt.Sprintf("row %d", i),
			Weird:     "quote \" backslash \\ newline \n <tag> &  ",
			Views:     int64(i) * 1000,
			Ratio:     float64(i) / 3,
			Active:    i%2 == 0,
			Address:   streamNested{City: "Lyon"},
			Tags:      []string{"a", "b"},
			CreatedAt: base.Add(time.Duration(i) * time.Hour),
		}
		if i%3 == 0 {
			out[i].Note = "n"
			out[i].Optional = &streamNested{City: "Nice"}
		}
		if i%5 == 0 {
			out[i].EmptyFKId = "x"
		}
	}
	return out
}

func get(t *testing.T, items interface{}, total *int, accept, query string) map[string]interface{} {
	t.Helper()
	app := fiber.New()
	app.Get("/rows", func(c fiber.Ctx) error {
		return SendHydraCollection(c, items, total, 20, 2, 20)
	})
	req := httptest.NewRequest("GET", "/rows"+query, nil)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	var got map[string]interface{}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, body)
	}
	return got
}

func want(t *testing.T, items interface{}, total *int, format, query string) map[string]interface{} {
	t.Helper()
	app := fiber.New()
	var out map[string]interface{}
	app.Get("/rows", func(c fiber.Ctx) error {
		view := &HydraView{ID: "x", Type: "hydra:PartialCollectionView"}
		params := map[string][]string{}
		for k, v := range c.Queries() {
			params[k] = []string{v}
		}
		view.ID = buildPaginationURL("/rows", params, 20, 2, 20)
		view.First = buildPaginationURL("/rows", params, 20, 1, 20)
		prev := buildPaginationURL("/rows", params, 20, 1, 20)
		view.Previous = &prev
		formatted := referenceFormatItems(items, "/rows", format, nil)
		setNavigation(view, total, reflect.ValueOf(formatted).Len(), 20, 2, "/rows", params, 20)
		b, err := json.Marshal(HydraCollection{
			Context: hydraContext, ID: "/rows", Type: "hydra:Collection",
			TotalItems: total, Member: formatted, View: view,
		})
		if err != nil {
			return err
		}
		return json.Unmarshal(b, &out)
	})
	if _, err := app.Test(httptest.NewRequest("GET", "/rows"+query, nil)); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestStreamedCollectionMatchesV07(t *testing.T) {
	total := 1234
	for _, n := range []int{0, 1, StreamThreshold - 1, StreamThreshold, 1000} {
		for _, f := range []struct{ accept, format string }{{"", "jsonld"}, {"application/json", "json"}} {
			for _, tot := range []*int{nil, &total} {
				name := fmt.Sprintf("n=%d/%s/total=%v", n, f.format, tot != nil)
				t.Run(name, func(t *testing.T) {
					items := rows(n)
					got := get(t, items, tot, f.accept, "?page=2")
					exp := want(t, items, tot, f.format, "?page=2")
					if !reflect.DeepEqual(got, exp) {
						gb, _ := json.Marshal(got)
						eb, _ := json.Marshal(exp)
						t.Fatalf("streamed != v0.7\n got: %.600s\nwant: %.600s", gb, eb)
					}
				})
			}
		}
	}
}

func TestStreamedCollectionPointerItems(t *testing.T) {
	src := rows(StreamThreshold + 5)
	ptrs := make([]*streamRow, len(src))
	for i := range src {
		ptrs[i] = &src[i]
	}
	got := get(t, ptrs, nil, "", "")
	exp := want(t, ptrs, nil, "jsonld", "")
	if !reflect.DeepEqual(got, exp) {
		t.Fatal("pointer members must encode like values")
	}
}

func TestStreamedCollectionSetsHeaders(t *testing.T) {
	app := fiber.New()
	app.Get("/rows", func(c fiber.Ctx) error {
		return SendHydraCollection(c, rows(StreamThreshold+1), nil, 20, 1, 20)
	})
	resp, err := app.Test(httptest.NewRequest("GET", "/rows", nil))
	if err != nil {
		t.Fatal(err)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/ld+json" {
		t.Errorf("Content-Type = %q", ct)
	}
}
