package gateway

import (
	"net/http"
	"testing"
)

func TestNativeRouteRegistryAllowsExactlySpecifiedOperations(t *testing.T) {
	tests := []struct {
		protocol Protocol
		method   string
		path     string
		upstream string
	}{
		{ProtocolResponses, http.MethodPost, "/v1/responses", "/responses"},
		{ProtocolResponses, http.MethodPost, "/v1/responses/compact", "/responses/compact"},
		{ProtocolResponses, http.MethodPost, "/v1/responses/input_tokens", "/responses/input_tokens"},
		{ProtocolResponses, http.MethodGet, "/v1/responses/resp_1", "/responses/resp_1"},
		{ProtocolResponses, http.MethodDelete, "/v1/responses/resp_1", "/responses/resp_1"},
		{ProtocolResponses, http.MethodPost, "/v1/responses/resp_1/cancel", "/responses/resp_1/cancel"},
		{ProtocolResponses, http.MethodGet, "/v1/responses/resp_1/input_items", "/responses/resp_1/input_items"},
		{ProtocolAnthropic, http.MethodPost, "/anthropic/v1/messages", "/messages"},
		{ProtocolAnthropic, http.MethodPost, "/anthropic/v1/messages/count_tokens", "/messages/count_tokens"},
		{ProtocolAnthropic, http.MethodGet, "/anthropic/v1/models", "/models"},
		{ProtocolAnthropic, http.MethodGet, "/anthropic/v1/models/model_1", "/models/model_1"},
		{ProtocolAnthropic, http.MethodGet, "/anthropic/v1/files", "/files"},
		{ProtocolAnthropic, http.MethodPost, "/anthropic/v1/files", "/files"},
		{ProtocolAnthropic, http.MethodGet, "/anthropic/v1/files/file_1", "/files/file_1"},
		{ProtocolAnthropic, http.MethodDelete, "/anthropic/v1/files/file_1", "/files/file_1"},
		{ProtocolAnthropic, http.MethodGet, "/anthropic/v1/files/file_1/content", "/files/file_1/content"},
		{ProtocolAnthropic, http.MethodPost, "/v1/messages", "/messages"},
		{ProtocolAnthropic, http.MethodPost, "/v1/messages/count_tokens", "/messages/count_tokens"},
	}
	for _, tc := range tests {
		route, matched, methodAllowed := routeRequest(tc.method, tc.path)
		if !matched || !route.pathAllowed || !methodAllowed || route.protocol != tc.protocol || route.upstream != tc.upstream {
			t.Errorf("%s %s: route=%+v matched=%v methodAllowed=%v", tc.method, tc.path, route, matched, methodAllowed)
		}
	}
}

func TestNativeRouteRegistryRejectsUnspecifiedOperations(t *testing.T) {
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/v1/responses"},
		{http.MethodPost, "/v1/responses/resp_1/input_items"},
		{http.MethodGet, "/v1/responses/resp_1/unknown"},
		{http.MethodGet, "/v1/messages"},
		{http.MethodPost, "/anthropic/v1/models"},
		{http.MethodGet, "/anthropic/v1/files/file_1/content/extra"},
		{http.MethodPost, "/anthropic/v1/messages/extra"},
	} {
		route, matched, methodAllowed := routeRequest(tc.method, tc.path)
		if !matched || (route.pathAllowed && methodAllowed) {
			t.Errorf("unspecified operation accepted: %s %s route=%+v", tc.method, tc.path, route)
		}
	}
}
