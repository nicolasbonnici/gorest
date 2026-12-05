package pagination

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"strconv"

	"github.com/gofiber/fiber/v3"
	"github.com/nicolasbonnici/gorest/response"
	"github.com/nicolasbonnici/gorest/serializer"
)

type HydraView struct {
	ID       string  `json:"@id"`
	Type     string  `json:"@type"`
	First    string  `json:"hydra:first"`
	Last     *string `json:"hydra:last,omitempty"`
	Previous *string `json:"hydra:previous,omitempty"`
	Next     *string `json:"hydra:next,omitempty"`
}

type HydraCollection struct {
	Context    string      `json:"@context"`
	ID         string      `json:"@id"`
	Type       string      `json:"@type"`
	TotalItems *int        `json:"hydra:totalItems,omitempty"`
	Member     interface{} `json:"hydra:member"`
	View       *HydraView  `json:"hydra:view"`
}

// setNavigation fills in the next/last links.
//
// Without a total — the caller asked for no count, or only an estimate that
// must not drive navigation — a full page is the only evidence that more rows
// exist, so next is offered on a full page and last is omitted entirely.
func setNavigation(view *HydraView, total *int, itemCount, limit, page int, basePath string, params url.Values, defaultLimit int) {
	if limit <= 0 {
		// Everything came back in one page: nowhere left to navigate.
		return
	}

	if total == nil {
		if itemCount >= limit {
			nextURL := buildPaginationURL(basePath, params, limit, page+1, defaultLimit)
			view.Next = &nextURL
		}
		return
	}

	lastPage := (*total + limit - 1) / limit
	if page < lastPage {
		nextURL := buildPaginationURL(basePath, params, limit, page+1, defaultLimit)
		view.Next = &nextURL
	}

	lastURL := buildPaginationURL(basePath, params, limit, lastPage, defaultLimit)
	view.Last = &lastURL
}

func ParseIntQuery(c fiber.Ctx, key string, defaultValue, maxValue int) int {
	valueStr := c.Query(key)
	if valueStr == "" {
		return defaultValue
	}

	value, err := strconv.Atoi(valueStr)
	if err != nil || value < 0 {
		return defaultValue
	}

	if value > maxValue {
		return maxValue
	}

	return value
}

func buildPaginationURL(basePath string, params url.Values, limit, page, defaultLimit int) string {
	newParams := url.Values{}
	for k, v := range params {
		if k == "limit" || k == "page" {
			continue
		}

		if len(v) > 0 && v[0] != "" {
			newParams[k] = v
		}
	}

	if limit > 0 && limit != defaultLimit {
		newParams.Set("limit", strconv.Itoa(limit))
	}

	if page > 1 {
		newParams.Set("page", strconv.Itoa(page))
	}

	if len(newParams) > 0 {
		return basePath + "?" + newParams.Encode()
	}
	return basePath
}

func SendHydraCollectionWithExpanded(c fiber.Ctx, expandedItems []interface{}, total *int, limit, page, defaultLimit int) error {
	basePath := c.Path()
	queryParams := c.Request().URI().QueryArgs()
	parsedParams := make(url.Values)
	for key, value := range queryParams.All() {
		parsedParams.Add(string(key), string(value))
	}

	currentURL := buildPaginationURL(basePath, parsedParams, limit, page, defaultLimit)

	view := &HydraView{
		ID:    currentURL,
		Type:  "hydra:PartialCollectionView",
		First: buildPaginationURL(basePath, parsedParams, limit, 1, defaultLimit),
	}

	if page > 1 {
		prevURL := buildPaginationURL(basePath, parsedParams, limit, page-1, defaultLimit)
		view.Previous = &prevURL
	}

	setNavigation(view, total, len(expandedItems), limit, page, basePath, parsedParams, defaultLimit)

	format := response.DetermineFormat(c)
	s := serializer.GetSerializer(format)
	expand := response.ParseExpandQuery(c)

	formattedItems := make([]interface{}, len(expandedItems))
	for i, item := range expandedItems {
		if itemMap, ok := item.(map[string]interface{}); ok {
			if format == "jsonld" {
				jsonBytes, _ := s.SerializeWithExpand(itemMap, basePath, expand)
				var enriched map[string]interface{}
				json.Unmarshal(jsonBytes, &enriched)
				delete(enriched, "@context")
				formattedItems[i] = enriched
			} else {
				formattedItems[i] = itemMap
			}
		} else {
			formattedItems[i] = item
		}
	}

	collection := HydraCollection{
		Context:    hydraContext,
		ID:         basePath,
		Type:       "hydra:Collection",
		TotalItems: total,
		Member:     formattedItems,
		View:       view,
	}

	return response.SendJSON(c, fiber.StatusOK, collection)
}

func SendHydraCollection(c fiber.Ctx, items interface{}, total *int, limit, page, defaultLimit int) error {
	basePath := c.Path()
	queryParams := c.Request().URI().QueryArgs()
	parsedParams := make(url.Values)
	for key, value := range queryParams.All() {
		parsedParams.Add(string(key), string(value))
	}

	currentURL := buildPaginationURL(basePath, parsedParams, limit, page, defaultLimit)

	view := &HydraView{
		ID:    currentURL,
		Type:  "hydra:PartialCollectionView",
		First: buildPaginationURL(basePath, parsedParams, limit, 1, defaultLimit),
	}

	if page > 1 {
		prevURL := buildPaginationURL(basePath, parsedParams, limit, page-1, defaultLimit)
		view.Previous = &prevURL
	}

	format := response.DetermineFormat(c)
	expand := response.ParseExpandQuery(c)

	val := reflect.ValueOf(items)
	if val.Kind() != reflect.Slice {
		// Not a collection the encoder can walk: keep the generic path.
		setNavigation(view, total, 0, limit, page, basePath, parsedParams, defaultLimit)
		return response.SendJSON(c, fiber.StatusOK, HydraCollection{
			Context: hydraContext, ID: basePath, Type: "hydra:Collection",
			TotalItems: total, Member: items, View: view,
		})
	}

	setNavigation(view, total, val.Len(), limit, page, basePath, parsedParams, defaultLimit)

	enc := &collectionEncoder{
		items:  val,
		path:   basePath,
		format: format,
		expand: expand,
		total:  total,
		view:   view,
	}

	response.SetCommonHeaders(c)
	response.SetContentTypeHeader(c, format)
	c.Status(fiber.StatusOK)

	// Below the threshold the page is encoded in place and sent with a
	// Content-Length. Above it the members are encoded as the client reads
	// them, so a 1000-row page never sits in memory three times over (typed
	// rows, per-row maps, the marshaled document) the way it used to.
	if val.Len() < StreamThreshold {
		buf := new(bytes.Buffer)
		enc.encode(buf)
		return c.Send(buf.Bytes())
	}
	return c.SendStreamWriter(func(w *bufio.Writer) {
		buf := new(bytes.Buffer)
		enc.encodeTo(w, buf)
	})
}

// StreamThreshold is the member count from which a collection is streamed
// instead of buffered.
var StreamThreshold = 100

const hydraContext = "http://www.w3.org/ns/hydra/context.jsonld"

// collectionEncoder writes a hydra:Collection with the same keys, in the same
// order, as json.Marshal of HydraCollection. It holds no reference to the
// request context: the stream writer runs after the handler has returned.
type collectionEncoder struct {
	items  reflect.Value
	path   string
	format string
	expand []string
	total  *int
	view   *HydraView
}

func (e *collectionEncoder) encode(buf *bytes.Buffer) {
	e.head(buf)
	for i := 0; i < e.items.Len(); i++ {
		e.member(buf, i)
	}
	e.tail(buf)
}

// encodeTo flushes buf to w after every member so memory stays bounded by
// one member, not the page. A write error means the client left; the rest of
// the page is dropped.
func (e *collectionEncoder) encodeTo(w *bufio.Writer, buf *bytes.Buffer) {
	e.head(buf)
	for i := 0; i < e.items.Len(); i++ {
		e.member(buf, i)
		if _, err := w.Write(buf.Bytes()); err != nil {
			return
		}
		buf.Reset()
	}
	e.tail(buf)
	if _, err := w.Write(buf.Bytes()); err != nil {
		return
	}
	_ = w.Flush()
}

func (e *collectionEncoder) head(buf *bytes.Buffer) {
	buf.WriteString(`{"@context":"` + hydraContext + `","@id":`)
	writeJSON(buf, e.path)
	buf.WriteString(`,"@type":"hydra:Collection"`)
	if e.total != nil {
		buf.WriteString(`,"hydra:totalItems":`)
		buf.WriteString(strconv.Itoa(*e.total))
	}
	buf.WriteString(`,"hydra:member":[`)
}

func (e *collectionEncoder) member(buf *bytes.Buffer, i int) {
	if i > 0 {
		buf.WriteByte(',')
	}
	item := e.items.Index(i).Interface()
	if e.format == "jsonld" {
		serializer.AppendLDMember(buf, item, e.path, e.expand)
	} else {
		serializer.AppendJSONMember(buf, item)
	}
}

func (e *collectionEncoder) tail(buf *bytes.Buffer) {
	buf.WriteString(`],"hydra:view":`)
	writeJSON(buf, e.view)
	buf.WriteByte('}')
}

func writeJSON(buf *bytes.Buffer, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		buf.WriteString("null")
		return
	}
	buf.Write(b)
}

func SendPaginatedError(c fiber.Ctx, statusCode int, message string) error {
	response.SetCommonHeaders(c)
	return c.Status(statusCode).JSON(fiber.Map{
		"@context":          "http://www.w3.org/ns/hydra/context.jsonld",
		"@type":             "hydra:Error",
		"hydra:title":       fmt.Sprintf("Error %d", statusCode),
		"hydra:description": message,
	})
}
