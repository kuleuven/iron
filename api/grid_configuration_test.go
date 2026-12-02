package api

import (
	"errors"
	"strings"
	"testing"

	"github.com/kuleuven/iron/msg"
)

func TestGridConfiguration(t *testing.T) {
	testAPI := newAPI()
	request := msg.GridConfigurationRequest{Namespace: "logical_quotas", OptionName: "enabled"}

	testAPI.Add(msg.GET_GRID_CONFIGURATION_VALUE_APN, request, msg.GridConfigurationResponse{OptionValue: "1"})

	if _, err := testAPI.GetGridConfiguration(t.Context(), request.Namespace, request.OptionName); !errors.Is(err, ErrRequiresAdmin) {
		t.Fatalf("expected admin error, got %v", err)
	}

	if err := testAPI.SetGridConfiguration(t.Context(), request.Namespace, request.OptionName, "1"); !errors.Is(err, ErrRequiresAdmin) {
		t.Fatalf("expected admin error, got %v", err)
	}

	admin := testAPI.AsAdmin()
	value, err := admin.GetGridConfiguration(t.Context(), request.Namespace, request.OptionName)

	if err != nil || value != "1" {
		t.Fatalf("got value %q and error %v", value, err)
	}

	request.OptionValue = "1"
	testAPI.Add(msg.SET_GRID_CONFIGURATION_VALUE_APN, request, msg.EmptyResponse{})

	if err := admin.SetGridConfiguration(t.Context(), request.Namespace, request.OptionName, request.OptionValue); err != nil {
		t.Fatal(err)
	}

	if len(testAPI.conn.Dialog) != 0 {
		t.Fatal("expected requests were not sent")
	}
}

func TestGridConfigurationErrors(t *testing.T) {
	testAPI := newAPI()
	admin := testAPI.AsAdmin()
	want := errors.New("server error")

	testAPI.AddResponse(want)

	if value, err := admin.GetGridConfiguration(t.Context(), "ns", "option"); !errors.Is(err, want) || value != "" {
		t.Fatalf("got value %q and error %v", value, err)
	}

	testAPI.AddResponse(want)

	if err := admin.SetGridConfiguration(t.Context(), "ns", "option", "value"); !errors.Is(err, want) {
		t.Fatalf("expected server error, got %v", err)
	}
}

func TestGridConfigurationFieldValidation(t *testing.T) {
	for i, name := range []string{"namespace", "option", "value"} {
		t.Run(name, func(t *testing.T) {
			testGridConfigurationField(t, i, name)
		})
	}
}

func testGridConfigurationField(t *testing.T, i int, name string) {
	t.Helper()

	testAPI := newAPI()
	admin := testAPI.AsAdmin()
	fields := []string{"ns", "option", "value"}
	fields[i] = strings.Repeat("x", 2699)
	request := msg.GridConfigurationRequest{Namespace: fields[0], OptionName: fields[1], OptionValue: fields[2]}
	testAPI.Add(msg.SET_GRID_CONFIGURATION_VALUE_APN, request, msg.EmptyResponse{})

	if err := admin.SetGridConfiguration(t.Context(), fields[0], fields[1], fields[2]); err != nil {
		t.Fatalf("maximum length should be accepted: %v", err)
	}

	for _, invalid := range []string{strings.Repeat("x", 2700), "before\x00after"} {
		fields[i] = invalid
		if err := admin.SetGridConfiguration(t.Context(), fields[0], fields[1], fields[2]); err == nil || !strings.Contains(err.Error(), name) {
			t.Fatalf("expected %s validation error, got %v", name, err)
		}

		if i < 2 {
			if _, err := admin.GetGridConfiguration(t.Context(), fields[0], fields[1]); err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("expected %s validation error, got %v", name, err)
			}
		}
	}
}
