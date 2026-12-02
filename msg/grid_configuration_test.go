package msg

import "testing"

func TestGridConfigurationWireFormat(t *testing.T) {
	request := GridConfigurationRequest{Namespace: "logical_quotas", OptionName: "enabled", OptionValue: "1"}
	tests := []struct {
		name     string
		protocol Protocol
		request  string
		response string
	}{
		{
			name:     "xml",
			protocol: XML,
			request:  "<GridConfigurationInp_PI><name_space>logical_quotas</name_space><option_name>enabled</option_name><option_value>1</option_value></GridConfigurationInp_PI>",
			response: "<GridConfigurationOut_PI><option_value>1</option_value></GridConfigurationOut_PI>",
		},
		{
			name:     "native",
			protocol: Native,
			request:  "logical_quotas\x00enabled\x001\x00",
			response: "1\x00",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			message, err := Marshal(request, tt.protocol, "RODS_API_REQ")
			if err != nil {
				t.Fatal(err)
			}

			if got := string(message.Body.Message); got != tt.request {
				t.Fatalf("unexpected request: got %q, want %q", got, tt.request)
			}

			responseMessage := Message{
				Header: Header{MessageLen: uint32(len(tt.response))},
				Body:   Body{Message: []byte(tt.response)},
			}

			var response GridConfigurationResponse

			if err := Unmarshal(responseMessage, tt.protocol, &response); err != nil {
				t.Fatal(err)
			}

			if response.OptionValue != "1" {
				t.Fatalf("unexpected response value: %q", response.OptionValue)
			}
		})
	}
}
