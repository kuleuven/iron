//nolint:goconst
package msg

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"reflect"
	"testing"
)

type countingWriter struct {
	bytes.Buffer
	writes int
}

func (c *countingWriter) Write(p []byte) (int, error) {
	c.writes++

	return c.Buffer.Write(p)
}

func TestMessageWriteWireFormat(t *testing.T) {
	tests := []struct {
		name       string
		bin        []byte
		wantWrites int
	}{
		{"no bin", nil, 1},
		{"small bin", []byte("hello"), 1},
		{"large bin", bytes.Repeat([]byte{1}, maxInlineBin+1), 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := Message{
				Header: Header{Type: testStr, MessageLen: 3, ErrorLen: 2, BsLen: uint32(len(tt.bin)), IntInfo: 7},
				Body:   Body{Message: []byte("abc"), Error: []byte("de")},
				Bin:    tt.bin,
			}

			hdr, err := xml.Marshal(m.Header)
			if err != nil {
				t.Fatal(err)
			}

			want := binary.BigEndian.AppendUint32(nil, uint32(len(hdr)))
			want = append(want, hdr...)
			want = append(want, "abcde"...)
			want = append(want, tt.bin...)

			var w countingWriter

			if err := m.Write(&w); err != nil {
				t.Fatal(err)
			}

			if !bytes.Equal(w.Bytes(), want) {
				t.Fatalf("unexpected wire output: %q != %q", w.Bytes(), want)
			}

			if w.writes != tt.wantWrites {
				t.Fatalf("expected %d writes, got %d", tt.wantWrites, w.writes)
			}

			var read Message

			if err := read.Read(&w.Buffer); err != nil {
				t.Fatal(err)
			}

			if read.Header.IntInfo != 7 || !bytes.Equal(read.Bin, tt.bin) {
				t.Fatalf("unexpected roundtrip: %+v", read)
			}
		})
	}
}

func TestWriteIntInfo(t *testing.T) {
	tests := []struct {
		name    string
		obj     any
		intInfo int32
		want    int32
	}{
		{"int32 preserved", FileDescriptor(5), 0, 5},
		{"int32 wins over argument", FileDescriptor(5), 9, 5},
		{"zero int32 uses argument", FileDescriptor(0), 9, 9},
		{"struct uses argument", AuthRequest{}, 9, 9},
	}

	for _, tt := range tests {
		for _, ctx := range []bool{false, true} {
			t.Run(tt.name, func(t *testing.T) {
				var (
					buf bytes.Buffer
					err error
				)

				if ctx {
					err = WriteContext(t.Context(), &buf, tt.obj, nil, Native, testStr, tt.intInfo)
				} else {
					err = Write(&buf, tt.obj, nil, Native, testStr, tt.intInfo)
				}

				if err != nil {
					t.Fatal(err)
				}

				var m Message

				if err := m.Read(&buf); err != nil {
					t.Fatal(err)
				}

				if m.Header.IntInfo != tt.want {
					t.Fatalf("expected %d, got %d", tt.want, m.Header.IntInfo)
				}
			})
		}
	}
}

type (
	myInt    int64
	myString string
	myByte   uint8
	emptyXML struct{}
)

type namedFields struct {
	XMLName xml.Name `xml:"Named_PI"`
	N       myInt    `xml:"n"`
	S       myString `xml:"s"`
}

func TestMarshalInvalidInputs(t *testing.T) {
	var (
		nilReq *AuthRequest
		nilPtr *emptyXML
	)

	for _, obj := range []any{nil, nilReq, nilPtr, 5, "str"} {
		for _, proto := range []Protocol{Native, XML} {
			if _, err := Marshal(obj, proto, testStr); err == nil {
				t.Errorf("expected error for %#v", obj)
			}
		}
	}

	for _, obj := range []any{nil, nilReq, AuthRequest{}, &emptyXML{}, new(int64)} {
		for _, proto := range []Protocol{Native, XML} {
			if err := Unmarshal(Message{}, proto, obj); err == nil {
				t.Errorf("expected error for %#v", obj)
			}
		}
	}
}

func TestMarshalNamedBytes(t *testing.T) {
	m, err := Marshal([]myByte{1, 2, 3}, Native, testStr)
	if err != nil {
		t.Fatal(err)
	}

	var out []myByte

	if err := Unmarshal(*m, Native, &out); err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(out, []myByte{1, 2, 3}) {
		t.Fatalf("unexpected result %v", out)
	}
}

func TestEncodeDecodeCNamedTypes(t *testing.T) {
	in := namedFields{N: 1 << 40, S: "x"}

	body, err := EncodeC(in)
	if err != nil {
		t.Fatal(err)
	}

	want := append(binary.BigEndian.AppendUint64(nil, 1<<40), "x\x00"...)
	if !bytes.Equal(body, want) {
		t.Fatalf("unexpected encoding %q", body)
	}

	var out namedFields

	if err := DecodeC(body, &out); err != nil {
		t.Fatal(err)
	}

	if out.N != in.N || out.S != in.S {
		t.Fatalf("unexpected result %+v", out)
	}
}

func TestEncodeCIntRange(t *testing.T) {
	if _, err := EncodeC(AuthRequest{}); err != nil {
		t.Fatal(err)
	}

	type big struct {
		XMLName xml.Name `xml:"Big_PI"`
		N       int      `xml:"n"`
	}

	if _, err := EncodeC(big{N: 1 << 32}); !errors.Is(err, ErrIntRange) {
		t.Fatalf("expected ErrIntRange, got %v", err)
	}
}

func TestDecodeCStrictness(t *testing.T) {
	valid := "a\x00b\x00"

	tests := []struct {
		name    string
		payload string
		wantErr error
	}{
		{"exact", valid, nil},
		{"trailing nul padding", valid + "\x00\x00\x00", nil},
		{"trailing data", valid + "junk\x00", ErrTrailingData},
		{"trailing data after nul", valid + "\x00x", ErrTrailingData},
	}

	type twoStrings struct {
		XMLName xml.Name `xml:"Two_PI"`
		A       string   `xml:"a"`
		B       string   `xml:"b"`
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out twoStrings

			err := DecodeC([]byte(tt.payload), &out)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("expected %v, got %v", tt.wantErr, err)
			}
		})
	}
}

func TestDecodeCInvalidTargets(t *testing.T) {
	var (
		nilPtr *AuthRequest
		out    AuthRequest
	)

	for _, obj := range []any{nil, nilPtr, out, &emptyXML{}} {
		if err := DecodeC([]byte("a\x00"), obj); !errors.Is(err, ErrInvalidTarget) {
			t.Errorf("expected ErrInvalidTarget for %#v, got %v", obj, err)
		}
	}

	for _, obj := range []any{nil, nilPtr, emptyXML{}} {
		if _, err := EncodeC(obj); !errors.Is(err, ErrInvalidTarget) {
			t.Errorf("expected ErrInvalidTarget for %#v, got %v", obj, err)
		}
	}
}

func TestDecodeCDoesNotMutatePayload(t *testing.T) {
	backing := []byte("a\x00b\x00XYZ")
	payload := backing[:4]

	var out struct {
		XMLName xml.Name `xml:"Two_PI"`
		A       string   `xml:"a"`
		B       string   `xml:"b"`
	}

	if err := DecodeC(payload, &out); err != nil {
		t.Fatal(err)
	}

	if string(backing) != "a\x00b\x00XYZ" {
		t.Fatalf("backing array was modified: %q", backing)
	}
}

func TestDecodeCNullMarker(t *testing.T) {
	type withPtr struct {
		XMLName xml.Name        `xml:"P_PI"`
		P       *DataObjectInfo `xml:"DataObjInfo_PI"`
		S       string          `xml:"s"`
	}

	var out withPtr

	if err := DecodeC([]byte(anullstr+"\x00s\x00"), &out); err != nil {
		t.Fatal(err)
	}

	if out.P != nil || out.S != "s" {
		t.Fatalf("unexpected result %+v", out)
	}

	// A marker not followed by 0 is not a null marker.
	var str struct {
		XMLName xml.Name `xml:"S_PI"`
		S       string   `xml:"s"`
	}

	if err := DecodeC([]byte(anullstr+"x\x00"), &str); err != nil {
		t.Fatal(err)
	}

	if str.S != anullstr+"x" {
		t.Fatalf("unexpected string %q", str.S)
	}
}

func testBinBytesBufNative(t *testing.T, tt struct {
	name string
	data string
	wire string
},
) {
	in := BinBytesBuf{Length: len(tt.data), Data: tt.data}

	body, err := EncodeC(in)
	if err != nil {
		t.Fatal(err)
	}

	if string(body) != tt.wire {
		t.Fatalf("unexpected encoding %q", body)
	}

	var out BinBytesBuf

	if err := DecodeC(body, &out); err != nil {
		t.Fatal(err)
	}

	if out.Length != in.Length || out.Data != in.Data {
		t.Fatalf("unexpected result %+v", out)
	}

	// Embedded in another struct, followed by more fields.
	param := MsParam{Label: "l", Type: "STR_PI", InOut: "io", BinBytesBuf: in}

	body, err = EncodeC(param)
	if err != nil {
		t.Fatal(err)
	}

	var outParam MsParam

	if err := DecodeC(body, &outParam); err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(param.BinBytesBuf.Data, outParam.BinBytesBuf.Data) || outParam.Label != "l" {
		t.Fatalf("unexpected result %+v", outParam)
	}
}

func TestBinBytesBufNative(t *testing.T) {
	tests := []struct {
		name string
		data string
		wire string
	}{
		{"text", `{"a":1}`, "\x00\x00\x00\x07{\"a\":1}"},
		{"embedded zero", "a\x00b", "\x00\x00\x00\x03a\x00b"},
		{"empty", "", "\x00\x00\x00\x00" + anullstr + "\x00"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testBinBytesBufNative(t, tt)
		})
	}

	if _, err := EncodeC(BinBytesBuf{Length: 5, Data: "ab"}); !errors.Is(err, ErrInvalidSliceLength) {
		t.Fatalf("expected ErrInvalidSliceLength, got %v", err)
	}

	var out BinBytesBuf

	if err := DecodeC([]byte("\x00\x00\x00\x09ab"), &out); err == nil {
		t.Fatal("expected error for truncated data")
	}
}

func TestBinBytesBufXMLUnchanged(t *testing.T) {
	m, err := Marshal(BinBytesBuf{Length: 3, Data: "YWJj"}, XML, testStr)
	if err != nil {
		t.Fatal(err)
	}

	want := "<BinBytesBuf_PI><buflen>3</buflen><buf>YWJj</buf></BinBytesBuf_PI>"
	if string(m.Body.Message) != want {
		t.Fatalf("unexpected xml %q", m.Body.Message)
	}
}

func TestDataObjectInfoNextNative(t *testing.T) {
	in := DataObjectInfo{ObjPath: "/p"}

	body, err := EncodeC(in)
	if err != nil {
		t.Fatal(err)
	}

	var out DataObjectInfo

	if err := DecodeC(body, &out); err != nil {
		t.Fatal(err)
	}

	if out.ObjPath != "/p" || out.Next != 0 {
		t.Fatalf("unexpected result %+v", out)
	}

	m, err := Marshal(in, XML, testStr)
	if err != nil {
		t.Fatal(err)
	}

	if bytes.Contains(m.Body.Message, []byte("next")) {
		t.Fatalf("unexpected next in xml: %s", m.Body.Message)
	}
}

func TestKeyValAddLength(t *testing.T) {
	kv := SSKeyVal{Length: 5} // stale length is corrected
	kv.Add("a", "b")

	ii := IIKeyVal{Length: 5}
	ii.Add(1, 2)

	is := ISKeyVal{Length: 5}
	is.Add(1, "x")

	if kv.Length != 1 || ii.Length != 1 || is.Length != 1 {
		t.Fatalf("unexpected lengths %d %d %d", kv.Length, ii.Length, is.Length)
	}
}

func TestWireLen(t *testing.T) {
	if n, err := wireLen(10, testStr); err != nil || n != 10 {
		t.Fatalf("unexpected result %d %v", n, err)
	}

	if strconvIntBits() == 64 {
		if _, err := wireLen(1<<32, testStr); !errors.Is(err, ErrMessageTooLarge) {
			t.Fatalf("expected ErrMessageTooLarge, got %v", err)
		}
	}
}

func strconvIntBits() int {
	const bits = 32 << (^uint(0) >> 63)

	return bits
}

func TestLogSafe(t *testing.T) {
	if got := logSafe([]byte("plain")); got != "plain" {
		t.Fatalf("unexpected %q", got)
	}

	if got := logSafe([]byte{0, 1, 0xff}); got != "3 bytes: 0001ff" {
		t.Fatalf("unexpected %q", got)
	}
}

func TestXMLProcessing(t *testing.T) {
	tests := []struct {
		name string
		in   string
		pre  string
		post string
		cr   string
	}{
		{"plain", "<a>b</a>", "<a>b</a>", "<a>b</a>", "<a>b</a>"},
		{"escapes", "<a>&#34;&#39;&#x9;&#xA;&#xD;&amp;&lt;</a>", "<a>&quot;&apos;\t\n\r&amp;&lt;</a>", "<a>&#34;&#39;&#x9;&#xA;&#xD;&amp;&lt;</a>", "<a>&#34;&#39;&#x9;&#xA;&#xD;&amp;&lt;</a>"},
		{"unicode", "<a>é€😀</a>", "<a>é€😀</a>", "<a>é€😀</a>", "<a>é€😀</a>"},
		{"bare cr", "<a>x\ry\r</a>", "<a>x\ry\r</a>", "<a>x\ry\r</a>", "<a>x&#xD;y&#xD;</a>"},
		{"invalid char", "<a>x\x01y\uFFFEz</a>", "<a>x\x01y\uFFFEz</a>", "<a>x\uFFFDy\uFFFDz</a>", "<a>x\x01y\uFFFEz</a>"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := PreprocessXML([]byte(tt.in)); err != nil || string(got) != tt.pre {
				t.Errorf("preprocess: %q, %v", got, err)
			}

			if got, err := PostprocessXML([]byte(tt.in)); err != nil || string(got) != tt.post {
				t.Errorf("postprocess: %q, %v", got, err)
			}

			if got := fixBareCRInXML([]byte(tt.in)); string(got) != tt.cr {
				t.Errorf("fixBareCR: %q", got)
			}
		})
	}

	for _, in := range []string{"<a>\xff</a>", "<a>&#34;\xff</a>"} {
		if _, err := PreprocessXML([]byte(in)); !errors.Is(err, ErrInvalidUTF8) {
			t.Errorf("preprocess %q: expected ErrInvalidUTF8, got %v", in, err)
		}

		if _, err := PostprocessXML([]byte(in)); !errors.Is(err, ErrInvalidUTF8) {
			t.Errorf("postprocess %q: expected ErrInvalidUTF8, got %v", in, err)
		}
	}
}

func BenchmarkMessageWrite(b *testing.B) {
	m, err := Marshal(QueryResponse{RowCount: 1, AttributeCount: 1, SQLResult: []SQLResult{{AttributeIndex: 500, ResultLen: 1, Values: []string{"1"}}}}, Native, testStr)
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()

	for b.Loop() {
		if err := m.Write(&countingWriter{}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPostprocessXML(b *testing.B) {
	in := bytes.Repeat([]byte("<a>some text é</a>"), 1000)

	b.ReportAllocs()

	for b.Loop() {
		if _, err := PostprocessXML(in); err != nil {
			b.Fatal(err)
		}
	}
}
