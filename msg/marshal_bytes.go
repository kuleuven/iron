package msg

import "log/slog"

func marshalBytes(body []byte, msgType string) (*Message, error) {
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

func unmarshalBytes(msg Message, body *[]byte) error {
	if msg.Header.ErrorLen > 0 {
		slog.Warn("error is not empty", "err", logSafe(msg.Body.Error))
	}

	*body = msg.Body.Message

	return nil
}
