package msg

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"unicode/utf8"
)

var (
	// escapes from xml.Encode
	escQuot = []byte("&#34;") // shorter than "&quot;", \"
	escApos = []byte("&#39;") // shorter than "&apos;", \'
	escTab  = []byte("&#x9;")
	escNL   = []byte("&#xA;")
	escCR   = []byte("&#xD;")
	escFFFD = []byte("\uFFFD") // Unicode replacement character

	// escapes for irods
	irodsEscQuot = []byte("&quot;")
	irodsEscApos = []byte("&apos;")
)

// ErrInvalidUTF8 is returned if an invalid utf-8 character is found.
var ErrInvalidUTF8 = errors.New("invalid utf-8 character")

func marshalXML(obj any, msgType string) (*Message, error) {
	body, err := xml.Marshal(obj)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal irods message to xml: %w", err)
	}

	body, err = PreprocessXML(body)
	if err != nil {
		return nil, fmt.Errorf("failed to preprocess xml: %w", err)
	}

	n, err := wireLen(len(body), "message")
	if err != nil {
		return nil, err
	}

	return &Message{
		Header: Header{
			Type:       msgType,
			MessageLen: n,
		},
		Body: Body{
			Message: body,
		},
	}, nil
}

func unmarshalXML(msg Message, obj any) error {
	if msg.Header.MessageLen == 0 {
		// A CollectionOperationStat is a special case and allowed to be empty if the server doesn't send it
		if _, ok := obj.(*CollectionOperationStat); ok {
			return nil
		}

		return fmt.Errorf("message length is zero")
	}

	if msg.Header.ErrorLen > 0 {
		slog.Warn("error is not empty", "err", logSafe(msg.Body.Error))
	}

	body, err := PostprocessXML(msg.Body.Message)
	if err != nil {
		return fmt.Errorf("failed to postprocess xml: %w", err)
	}

	// Fix bare CR characters that iRODS sends in XML without proper encoding.
	// Go's XML unmarshaler converts bare CR (0x0d) to LF (0x0a), which breaks filenames
	// containing carriage returns. We encode bare CRs as &#xD; before unmarshaling.
	body = fixBareCRInXML(body)

	return xml.Unmarshal(body, obj)
}

// PreprocessXML translates output of xml.Marshal into XML that IRODS understands.
// The input is returned as is if no translation is needed.
func PreprocessXML(in []byte) ([]byte, error) {
	if bytes.IndexByte(in, '&') < 0 {
		if !utf8.Valid(in) {
			return in, ErrInvalidUTF8
		}

		return in, nil
	}

	buf := in
	out := &bytes.Buffer{}
	out.Grow(len(in))

	for len(buf) > 0 {
		// pass utf8 characters up to the next possible escape
		i := bytes.IndexByte(buf, '&')
		if i < 0 {
			i = len(buf)
		}

		if !utf8.Valid(buf[:i]) {
			return in, ErrInvalidUTF8
		}

		out.Write(buf[:i])

		buf = buf[i:]
		if len(buf) == 0 {
			break
		}

		switch {
		// turn &#34; into &quot;
		case bytes.HasPrefix(buf, escQuot):
			out.Write(irodsEscQuot)

			buf = buf[len(escQuot):]
		// turn &#39 into &apos; or '
		case bytes.HasPrefix(buf, escApos):
			out.Write(irodsEscApos)

			buf = buf[len(escApos):]
		// irods does not decode encoded tabs
		case bytes.HasPrefix(buf, escTab):
			out.WriteByte('\t')

			buf = buf[len(escTab):]
		// irods does not decode encoded carriage returns
		case bytes.HasPrefix(buf, escCR):
			out.WriteByte('\r')

			buf = buf[len(escCR):]
		// irods does not decode encoded newlines
		case bytes.HasPrefix(buf, escNL):
			out.WriteByte('\n')

			buf = buf[len(escNL):]
		default:
			out.WriteByte('&')

			buf = buf[1:]
		}
	}

	return out.Bytes(), nil
}

// PostprocessXML checks for invalid utf-8 characters.
// The input is returned as is if it contains no characters to replace.
func PostprocessXML(in []byte) ([]byte, error) {
	var out *bytes.Buffer

	for i := 0; i < len(in); {
		r, size := utf8.DecodeRune(in[i:])

		if r == utf8.RuneError && size == 1 {
			return in, ErrInvalidUTF8
		}

		if isValidChar(r) {
			if out != nil {
				out.Write(in[i : i+size])
			}
		} else {
			if out == nil {
				out = &bytes.Buffer{}
				out.Grow(len(in))
				out.Write(in[:i])
			}

			out.Write(escFFFD)
		}

		i += size
	}

	if out == nil {
		return in, nil
	}

	return out.Bytes(), nil
}

// fixBareCRInXML converts bare carriage return characters (0x0d) in XML to their
// encoded form (&#xD;). This is necessary because iRODS sometimes sends literal CR
// characters in XML instead of properly encoding them. Go's xml.Unmarshal treats
// bare CR as line-ending normalization and converts it to LF (0x0a), which corrupts
// filenames and metadata containing carriage returns.
// See: https://www.w3.org/TR/xml/#sec-line-ends
func fixBareCRInXML(in []byte) []byte {
	n := bytes.Count(in, []byte{'\r'})
	if n == 0 {
		return in
	}

	out := make([]byte, 0, len(in)+n*(len(escCR)-1))

	for _, c := range in {
		if c == '\r' {
			out = append(out, escCR...)
		} else {
			out = append(out, c)
		}
	}

	return out
}

func isValidChar(r rune) bool {
	return r == 0x09 ||
		r == 0x0A ||
		r == 0x0D ||
		r >= 0x20 && r <= 0xD7FF ||
		r >= 0xE000 && r <= 0xFFFD ||
		r >= 0x10000 && r <= 0x10FFFF
}
