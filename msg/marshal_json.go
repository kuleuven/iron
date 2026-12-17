package msg

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
)

var jsonSecretPattern = regexp.MustCompile(`"(password|response)"\s*:\s*"(?:\\.|[^"\\])*"`)

func redactJSONSecrets(s string) string {
	return jsonSecretPattern.ReplaceAllString(s, `"$1":"[REDACTED]"`)
}

func marshalJSON(obj any, protocol Protocol, msgType string) (*Message, error) {
	jsonBody, err := json.Marshal(obj)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal irods message to json: %w", err)
	}

	if TracePackages {
		slog.Debug("-> json", "body", redactJSONSecrets(string(jsonBody)))
	}

	xmlObject := BinBytesBuf{
		Length: len(jsonBody),
		Data:   string(jsonBody),
	}

	// only base64 encode for XML
	if protocol == XML {
		xmlObject.Data = base64.StdEncoding.EncodeToString(jsonBody)
	}

	return Marshal(xmlObject, protocol, msgType)
}

func unmarshalJSON(msg Message, protocol Protocol, obj any) error {
	var xmlObject BinBytesBuf

	err := Unmarshal(msg, protocol, &xmlObject)
	if err != nil {
		return err
	}

	jsonBody := []byte(xmlObject.Data)

	// only base64 decode for XML
	if protocol == XML {
		jsonBody, err = base64.StdEncoding.DecodeString(xmlObject.Data)
		if err != nil {
			return fmt.Errorf("failed to decode base64 data: %w", err)
		}
	}

	// remove trail \x00
	for i := range jsonBody {
		if jsonBody[i] == '\x00' {
			jsonBody = jsonBody[:i]

			break
		}
	}

	if TracePackages {
		slog.Debug("<- json", "body", string(jsonBody))
	}

	return json.Unmarshal(jsonBody, obj)
}
