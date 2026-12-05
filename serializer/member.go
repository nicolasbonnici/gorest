package serializer

import (
	"bytes"
	"encoding/json"
	"reflect"
)

var ldSerializer = &JSONLDSerializer{}

// AppendLDMember appends one collection member: the item's JSON-LD object
// without "@context", which the enclosing collection carries.
//
// It writes the typed encoding when it can and falls back, for that item only,
// to the map path that remains the reference behavior. A member therefore
// never fails half-written, which is what lets a collection stream to the
// client: its status line is gone before the last member is encoded.
func AppendLDMember(buf *bytes.Buffer, item any, path string, expand []string) {
	if len(expand) == 0 && appendFastLDMember(buf, item, path) {
		return
	}
	writeMarshaled(buf, ldSerializer.addTypeToItemExpand(item, path, expand))
}

// AppendJSONMember appends one collection member in plain JSON.
func AppendJSONMember(buf *bytes.Buffer, item any) {
	writeMarshaled(buf, item)
}

func appendFastLDMember(buf *bytes.Buffer, item any, path string) bool {
	val := reflect.ValueOf(item)
	for val.Kind() == reflect.Pointer {
		if val.IsNil() {
			return false
		}
		val = val.Elem()
	}
	if val.Kind() != reflect.Struct || hasCustomJSON(val.Type()) {
		return false
	}

	scratch := bufPool.Get().(*bytes.Buffer)
	scratch.Reset()
	defer bufPool.Put(scratch)

	if !writeLDItem(scratch, val, path, getLDPlan(val.Type())) {
		return false
	}
	buf.Write(scratch.Bytes())
	return true
}

// writeMarshaled writes v, or null when it cannot be encoded: the behavior of
// the code this replaces, which ignored the error and emitted a nil map.
func writeMarshaled(buf *bytes.Buffer, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		buf.WriteString("null")
		return
	}
	buf.Write(b)
}
