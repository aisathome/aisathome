// The connector API's golden files (testdata/connector/): the answers are the gateway's, written by its
// handlers (gateway/connector_json_test.go), and the request bodies are the BOINC bridge's
// (boinc/bridge/contract_test.go). Here each file must decode into its type with no field left over and encode
// back to the same bytes: the types in connector.go name every field, in the order and form it goes over the
// wire.
//
// SPDX-License-Identifier: Apache-2.0
package protocol

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// connectorFiles maps each file in testdata/connector/ to its type.
var connectorFiles = map[string]any{
	"demand.json":                    Demand{},
	"demand-untiered.json":           Demand{},
	"pilot-create-request.json":      PilotCreateRequest{},
	"pilot-create-chat-request.json": PilotCreateRequest{},
	"pilot-create.json":              NewPilot{},
	"pilot-create-chat.json":         NewPilot{},
	"pilots.json":                    PilotList{},
	"bind-request.json":              PilotBindRequest{},
	"pilot-bind.json":                PilotAnswer{},
	"reported-request.json":          PilotReportRequest{},
	"reported-host-request.json":     ReportedHost{},
	"pilot-reported.json":            PilotAnswer{},
	"credit-pending.json":            PilotCredit{},
	"credit-final.json":              PilotCredit{},
	"credit-withheld.json":           PilotCredit{},
	"requests.json":                  RequestList{},
	"answer-link.json":               RequestAnswer{},
	"answer-email-taken.json":        RequestAnswer{},
	"answer-password.json":           RequestAnswer{},
	"request-result.json":            RequestResult{},
	"request-result-failed.json":     RequestResult{},
	"request-result-password.json":   RequestResult{},
	"ban-notices.json":               BanNoticeList{},
	"ban-notice-request.json":        BanNoticeRequest{},
	"ban-notice-sent.json":           BanNoticeResult{},
	"ban-notice-unsent.json":         BanNoticeResult{},
	"hosts-request.json":             HostReport{},
	"error.json":                     ErrorBody{},
}

func TestConnectorGolden(t *testing.T) {
	ents, err := os.ReadDir(filepath.Join("testdata", "connector"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	for name := range connectorFiles {
		if !slices.Contains(names, name) {
			t.Errorf("%s is missing", name)
		}
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			typ, ok := connectorFiles[name]
			if !ok {
				t.Fatalf("no type for %s in connectorFiles", name)
			}
			want, err := os.ReadFile(filepath.Join("testdata", "connector", name))
			if err != nil {
				t.Fatal(err)
			}
			v := reflect.New(reflect.TypeOf(typ))
			dec := json.NewDecoder(bytes.NewReader(want))
			dec.DisallowUnknownFields()
			if err := dec.Decode(v.Interface()); err != nil {
				t.Fatalf("decoding: %v", err)
			}
			got, err := json.Marshal(v.Interface())
			if err != nil {
				t.Fatal(err)
			}
			if got = append(got, '\n'); !bytes.Equal(got, want) {
				t.Errorf("encodes to\n%s\nnot\n%s", got, want)
			}
		})
	}
}

func TestConnectorPath(t *testing.T) {
	for _, c := range []struct {
		path string
		args []string
		want string
	}{
		{ConnectorDemandPath, nil, "/demand"},
		{ConnectorBindPath, []string{"p-0123456789ab"}, "/pilots/p-0123456789ab/bind"},
		{ConnectorBanNoticePath, []string{"a/b c"}, "/ban-notices/a%2Fb%20c"},
		{ConnectorCreditPath, nil, "/pilots/{pid}/credit"},
		{"/a/{x}/b/{y}", []string{"1", "2"}, "/a/1/b/2"},
	} {
		if got := ConnectorPath(c.path, c.args...); got != c.want {
			t.Errorf("ConnectorPath(%q, %q) = %q, want %q", c.path, c.args, got, c.want)
		}
	}
}

func TestConnectorIDs(t *testing.T) {
	for _, c := range []struct {
		name string
		f    func(string) bool
		yes  []string
		no   []string
	}{
		{"ValidConnectorID", ValidConnectorID, []string{"boinc", "a", "boinc-2", strings.Repeat("a", 32)},
			[]string{"", "-boinc", "BOINC", "bo_inc", strings.Repeat("a", 33)}},
		{"ValidExtID", ValidExtID, []string{"5", "h6", "a.b_c:d-e", strings.Repeat("9", 64)},
			[]string{"", "_5", "a@b", "a b", strings.Repeat("9", 65)}},
		{"ValidTierName", ValidTierName, []string{"standard", "big", "big_2", "b-2"}, []string{"", "Big", "-big", strings.Repeat("b", 33)}},
		{"ValidRequestID", ValidRequestID, []string{"r-0123456789abcdef"}, []string{"", "r-0123456789ABCDEF", "r-0123456789abcde", "x-0123456789abcdef"}},
	} {
		for _, s := range c.yes {
			if !c.f(s) {
				t.Errorf("%s(%q) = false", c.name, s)
			}
		}
		for _, s := range c.no {
			if c.f(s) {
				t.Errorf("%s(%q) = true", c.name, s)
			}
		}
	}
	for key, want := range map[string]string{"900_0123456789abcdef0123456789abcdef": "900", "a.b:c-d_0123456789abcdef": "a.b:c-d", "9_x_0123456789abcdef": ""} {
		if user, ok := AttachKeyUser(key); user != want || ok != (want != "") {
			t.Errorf("AttachKeyUser(%q) = %q, %v; want %q", key, user, ok, want)
		}
	}
	for _, key := range []string{"", "900", "900_short", "_0123456789abcdef", "a@b_0123456789abcdef"} {
		if _, ok := AttachKeyUser(key); ok {
			t.Errorf("AttachKeyUser(%q) took it", key)
		}
	}
}

// The values that go over the wire as they are.
func TestConnectorConstants(t *testing.T) {
	for _, c := range []struct{ got, want any }{
		{ConnectorPrefix, "/v1/connectors/"}, {ConnectorDemandPath, "/demand"}, {ConnectorPilotsPath, "/pilots"},
		{ConnectorPilotPath, "/pilots/{pid}"}, {ConnectorBindPath, "/pilots/{pid}/bind"}, {ConnectorReportedPath, "/pilots/{pid}/reported"},
		{ConnectorCreditPath, "/pilots/{pid}/credit"}, {ConnectorRequestsPath, "/requests"}, {ConnectorRequestPath, "/requests/{rid}"},
		{ConnectorBanNoticesPath, "/ban-notices"}, {ConnectorBanNoticePath, "/ban-notices/{user}"},
		{ConnectorBodyMax, 4096}, {PilotListState, "state"}, {PilotListLimit, "limit"}, {PilotListDefault, 100}, {PilotListMax, 500},
		{RequestListMax, 50},
		{strings.Join(PilotStates(), ","), "created,bound,connected,disconnected,ended"},
		{strings.Join(PilotOutcomes(), ","), "success,error,cancelled,expired"},
		{PilotAccountLinked, "linked"}, {PilotAccountUnclaimed, "unclaimed"},
		{DemandUnconnected, "unconnected"}, {DemandOutstanding, "outstanding"},
		{RequestCreateLink, "create_link"}, {RequestClaim, "claim"}, {RequestShowPassword, "show_password"}, {RequestSetEmail, "set_email"},
		{RequestPending, "pending"}, {RequestVerified, "verified"}, {RequestDone, "done"}, {RequestFailed, "failed"},
		{ReasonEmailTaken, "email_taken"}, {RequestIDPrefix, "r-"}, {RequestIDHexLen, 16},
	} {
		if c.got != c.want {
			t.Errorf("%v, want %v", c.got, c.want)
		}
	}
}
