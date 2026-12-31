package hub

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type rtFunc func(req *http.Request, body []byte) (int, string)

func (f rtFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
		_ = req.Body.Close()
	}
	status, resp := f(req, body)
	return &http.Response{
		StatusCode: status,
		Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(resp)),
		Request:    req,
	}, nil
}

func clientFor(f rtFunc) *http.Client { return &http.Client{Transport: f} }

var (
	_ DNSRecordManager = (*tencentDNS)(nil)
	_ DNSRecordManager = (*cloudflareDNS)(nil)
	_ DNSRecordManager = (*aliyunDNS)(nil)
	_ DNSRecordManager = (*huaweiDNS)(nil)
	_ DNSRecordManager = (*route53DNS)(nil)
	_ DNSRecordManager = (*hookDNS)(nil)
)

func TestHookProviderRecordActions(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "hook.log")
	scriptPath := filepath.Join(dir, "hook.sh")
	script := "#!/bin/sh\nprintf '%s|%s|%s|%s\\n' \"$T3HARBOR_DNS_ACTION\" \"$T3HARBOR_DNS_FQDN\" \"$T3HARBOR_DNS_VALUE\" \"$T3HARBOR_DNS_TYPE\" >> " + logPath + "\n"
	if err := os.WriteFile(scriptPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	p := &hookDNS{command: "sh " + scriptPath}
	ctx := context.Background()
	if err := p.Present(ctx, "_acme-challenge.example.test", "txt-value"); err != nil {
		t.Fatalf("Present: %v", err)
	}
	if err := p.UpsertRecord(ctx, "connect.example.test", "A", "203.0.113.10", 600); err != nil {
		t.Fatalf("UpsertRecord: %v", err)
	}
	if err := p.UpsertRecord(ctx, "*.example.test", "AAAA", "2001:db8::10", 600); err != nil {
		t.Fatalf("UpsertRecord AAAA: %v", err)
	}
	if err := p.Cleanup(ctx, "_acme-challenge.example.test", "txt-value"); err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	want := []string{
		"present|_acme-challenge.example.test|txt-value|TXT",
		"upsert|connect.example.test|203.0.113.10|A",
		"upsert|*.example.test|2001:db8::10|AAAA",
		"cleanup|_acme-challenge.example.test|txt-value|TXT",
	}
	if len(lines) != len(want) {
		t.Fatalf("hook calls = %q", lines)
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Fatalf("hook call %d = %q, want %q", i, lines[i], want[i])
		}
	}

	failing := &hookDNS{command: "exit 7"}
	if err := failing.UpsertRecord(ctx, "connect.example.test", "A", "203.0.113.10", 600); err == nil || !strings.Contains(err.Error(), "upsert") {
		t.Fatalf("failing hook err = %v", err)
	}
}

func TestCloudflareUpsertRecord(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	var createBody, putBody map[string]any
	existing := []map[string]string{}
	handler := func(req *http.Request, body []byte) (int, string) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, req.Method+" "+req.URL.Path)
		if req.Header.Get("Authorization") != "Bearer cf-token" {
			t.Errorf("authorization = %q", req.Header.Get("Authorization"))
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/client/v4/zones":
			name := req.URL.Query().Get("name")
			if name == "example.test" {
				return 200, `{"success":true,"result":[{"id":"zone1","name":"example.test"}]}`
			}
			return 200, `{"success":true,"result":[]}`
		case req.Method == http.MethodGet && req.URL.Path == "/client/v4/zones/zone1/dns_records":
			if req.URL.Query().Get("type") != "A" || req.URL.Query().Get("name") != "connect.example.test" {
				t.Errorf("dns_records query = %s", req.URL.RawQuery)
			}
			data, _ := json.Marshal(existing)
			return 200, `{"success":true,"result":` + string(data) + `}`
		case req.Method == http.MethodPost && req.URL.Path == "/client/v4/zones/zone1/dns_records":
			_ = json.Unmarshal(body, &createBody)
			return 200, `{"success":true,"result":{"id":"r-new"}}`
		case req.Method == http.MethodPut && strings.HasPrefix(req.URL.Path, "/client/v4/zones/zone1/dns_records/"):
			_ = json.Unmarshal(body, &putBody)
			return 200, `{"success":true,"result":{}}`
		case req.Method == http.MethodDelete:
			return 200, `{"success":true,"result":{"id":"deleted"}}`
		}
		return 500, `{"success":false,"errors":[{"code":1,"message":"unexpected"}]}`
	}
	p := &cloudflareDNS{client: clientFor(handler), token: "cf-token"}

	// Create when no record exists.
	if err := p.UpsertRecord(context.Background(), "connect.example.test", "A", "203.0.113.10", 600); err != nil {
		t.Fatalf("create: %v", err)
	}
	if createBody["type"] != "A" || createBody["name"] != "connect.example.test" || createBody["content"] != "203.0.113.10" || createBody["proxied"] != false {
		t.Fatalf("create body = %v", createBody)
	}

	// Update the first record and remove duplicates.
	calls = nil
	existing = []map[string]string{{"id": "r1", "content": "1.1.1.1"}, {"id": "r2", "content": "2.2.2.2"}}
	if err := p.UpsertRecord(context.Background(), "connect.example.test", "A", "203.0.113.10", 600); err != nil {
		t.Fatalf("update: %v", err)
	}
	if putBody["content"] != "203.0.113.10" || putBody["proxied"] != false {
		t.Fatalf("put body = %v", putBody)
	}
	joined := strings.Join(calls, "\n")
	if !strings.Contains(joined, "PUT /client/v4/zones/zone1/dns_records/r1") || !strings.Contains(joined, "DELETE /client/v4/zones/zone1/dns_records/r2") {
		t.Fatalf("calls = %s", joined)
	}
}

func TestTencentUpsertRecord(t *testing.T) {
	var mu sync.Mutex
	var actions []string
	var modified, created map[string]any
	var deleted []float64
	existing := []map[string]any{}
	handler := func(req *http.Request, body []byte) (int, string) {
		mu.Lock()
		defer mu.Unlock()
		action := req.Header.Get("X-TC-Action")
		actions = append(actions, action)
		if !strings.HasPrefix(req.Header.Get("Authorization"), "TC3-HMAC-SHA256 Credential=ak/") {
			t.Errorf("authorization = %q", req.Header.Get("Authorization"))
		}
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		switch action {
		case "DescribeRecordList":
			if payload["Domain"] == "connect.example.test" {
				return 200, `{"Response":{"Error":{"Code":"ResourceNotFound.NoDataOfDomain","Message":"no such domain"}}}`
			}
			if payload["RecordType"] == "A" {
				if payload["Subdomain"] != "connect" {
					t.Errorf("subdomain = %v", payload["Subdomain"])
				}
				data, _ := json.Marshal(existing)
				return 200, `{"Response":{"RecordList":` + string(data) + `}}`
			}
			return 200, `{"Response":{"RecordList":[]}}`
		case "CreateRecord":
			created = payload
			return 200, `{"Response":{"RecordId":5}}`
		case "ModifyRecord":
			modified = payload
			return 200, `{"Response":{"RecordId":5}}`
		case "DeleteRecord":
			id, _ := payload["RecordId"].(float64)
			deleted = append(deleted, id)
			return 200, `{"Response":{}}`
		}
		return 200, `{"Response":{"Error":{"Code":"UnsupportedOperation","Message":"unexpected"}}}`
	}
	p := &tencentDNS{client: clientFor(handler), secretID: "ak", secretKey: "sk"}

	if err := p.UpsertRecord(context.Background(), "connect.example.test", "A", "203.0.113.10", 600); err != nil {
		t.Fatalf("create: %v", err)
	}
	if created["Domain"] != "example.test" || created["SubDomain"] != "connect" || created["RecordType"] != "A" || created["Value"] != "203.0.113.10" {
		t.Fatalf("create payload = %v", created)
	}

	modified, deleted = nil, nil
	existing = []map[string]any{{"RecordId": 11, "Value": "1.1.1.1"}, {"RecordId": 12, "Value": "2.2.2.2"}}
	if err := p.UpsertRecord(context.Background(), "connect.example.test", "A", "203.0.113.10", 600); err != nil {
		t.Fatalf("update: %v", err)
	}
	if modified["RecordId"] != float64(11) || modified["Value"] != "203.0.113.10" || modified["RecordType"] != "A" {
		t.Fatalf("modify payload = %v", modified)
	}
	if len(deleted) != 1 || deleted[0] != 12 {
		t.Fatalf("deleted = %v", deleted)
	}
}

func TestAliyunUpsertRecord(t *testing.T) {
	var mu sync.Mutex
	var updates, adds []url.Values
	existing := []map[string]any{}
	handler := func(req *http.Request, body []byte) (int, string) {
		mu.Lock()
		defer mu.Unlock()
		q, err := url.ParseQuery(string(body))
		if err != nil {
			t.Fatalf("parse form: %v", err)
		}
		if !strings.Contains(req.Header.Get("Authorization"), "Signature=") && q.Get("Signature") == "" {
			t.Errorf("missing signature")
		}
		switch q.Get("Action") {
		case "DescribeDomainRecords":
			if q.Get("DomainName") == "connect.example.test" {
				return 400, `{"Code":"InvalidDomainName.NoExist","Message":"no such domain"}`
			}
			if q.Get("PageSize") == "1" {
				return 200, `{}`
			}
			data, _ := json.Marshal(existing)
			return 200, `{"DomainRecords":{"Record":` + string(data) + `}}`
		case "UpdateDomainRecord":
			updates = append(updates, q)
			return 200, `{}`
		case "AddDomainRecord":
			adds = append(adds, q)
			return 200, `{}`
		case "DeleteDomainRecord":
			return 200, `{}`
		}
		return 400, `{"Code":"Unexpected","Message":"unexpected"}`
	}
	p := &aliyunDNS{client: clientFor(handler), accessKey: "ak", secret: "sk"}

	if err := p.UpsertRecord(context.Background(), "connect.example.test", "A", "203.0.113.10", 600); err != nil {
		t.Fatalf("create: %v", err)
	}
	if len(adds) != 1 || adds[0].Get("DomainName") != "example.test" || adds[0].Get("RR") != "connect" || adds[0].Get("Type") != "A" || adds[0].Get("Value") != "203.0.113.10" {
		t.Fatalf("add calls = %v", adds)
	}

	updates, adds = nil, nil
	existing = []map[string]any{
		{"RecordId": "1", "RR": "connect", "Type": "A", "Value": "1.1.1.1"},
		{"RecordId": "2", "RR": "connect", "Type": "A", "Value": "2.2.2.2"},
		{"RecordId": "3", "RR": "other", "Type": "A", "Value": "3.3.3.3"},
	}
	if err := p.UpsertRecord(context.Background(), "connect.example.test", "A", "203.0.113.10", 600); err != nil {
		t.Fatalf("update: %v", err)
	}
	if len(updates) != 1 || updates[0].Get("RecordId") != "1" || updates[0].Get("Value") != "203.0.113.10" || updates[0].Get("RR") != "connect" {
		t.Fatalf("update calls = %v", updates)
	}
}

func TestHuaweiUpsertRecord(t *testing.T) {
	var mu sync.Mutex
	var wroteMethod, wrotePath string
	var wroteBody map[string]any
	existing := []map[string]any{}
	handler := func(req *http.Request, body []byte) (int, string) {
		mu.Lock()
		defer mu.Unlock()
		if !strings.HasPrefix(req.Header.Get("Authorization"), "SDK-HMAC-SHA256 Access=ak,") {
			t.Errorf("authorization = %q", req.Header.Get("Authorization"))
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v2/zones":
			name := req.URL.Query().Get("name")
			if name == "example.test." {
				return 200, `{"zones":[{"id":"z1","name":"example.test."}]}`
			}
			return 200, `{"zones":[]}`
		case req.Method == http.MethodGet && req.URL.Path == "/v2/zones/z1/recordsets":
			if req.URL.Query().Get("name") != "connect.example.test." || req.URL.Query().Get("type") != "A" {
				t.Errorf("recordsets query = %s", req.URL.RawQuery)
			}
			data, _ := json.Marshal(map[string]any{"recordsets": existing})
			return 200, string(data)
		case req.Method == http.MethodPut && strings.HasPrefix(req.URL.Path, "/v2/zones/z1/recordsets/"):
			wroteMethod, wrotePath = req.Method, req.URL.Path
			_ = json.Unmarshal(body, &wroteBody)
			return 200, `{}`
		case req.Method == http.MethodPost && req.URL.Path == "/v2/zones/z1/recordsets":
			wroteMethod, wrotePath = req.Method, req.URL.Path
			_ = json.Unmarshal(body, &wroteBody)
			return 200, `{}`
		case req.Method == http.MethodDelete:
			return 200, `{}`
		}
		return 400, `{"error":"unexpected"}`
	}
	p := &huaweiDNS{client: clientFor(handler), accessKey: "ak", secretKey: "sk"}

	if err := p.UpsertRecord(context.Background(), "connect.example.test", "A", "203.0.113.10", 600); err != nil {
		t.Fatalf("create: %v", err)
	}
	if wroteMethod != http.MethodPost || wroteBody["name"] != "connect.example.test." || wroteBody["type"] != "A" {
		t.Fatalf("create = %s %s %v", wroteMethod, wrotePath, wroteBody)
	}
	recs, _ := wroteBody["records"].([]any)
	if len(recs) != 1 || recs[0] != "203.0.113.10" {
		t.Fatalf("records = %v", wroteBody["records"])
	}

	existing = []map[string]any{{"id": "rs1"}}
	wroteMethod, wrotePath, wroteBody = "", "", nil
	if err := p.UpsertRecord(context.Background(), "connect.example.test", "A", "203.0.113.10", 600); err != nil {
		t.Fatalf("update: %v", err)
	}
	if wroteMethod != http.MethodPut || wrotePath != "/v2/zones/z1/recordsets/rs1" || wroteBody["type"] != "A" {
		t.Fatalf("update = %s %s %v", wroteMethod, wrotePath, wroteBody)
	}
}

func TestRoute53UpsertRecord(t *testing.T) {
	var mu sync.Mutex
	var body string
	handler := func(req *http.Request, data []byte) (int, string) {
		mu.Lock()
		defer mu.Unlock()
		if !strings.HasPrefix(req.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=ak/") {
			t.Errorf("authorization = %q", req.Header.Get("Authorization"))
		}
		if req.Method == http.MethodGet && req.URL.Path == "/2013-04-01/hostedzone" {
			if req.URL.Query().Get("dnsname") == "example.test." {
				return 200, `<ListHostedZonesResponse><HostedZones><HostedZone><Id>/hostedzone/Z1</Id><Name>example.test.</Name></HostedZone></HostedZones></ListHostedZonesResponse>`
			}
			return 200, `<ListHostedZonesResponse><HostedZones></HostedZones></ListHostedZonesResponse>`
		}
		if req.Method == http.MethodPost && req.URL.Path == "/2013-04-01/hostedzone/Z1/rrset/" {
			body = string(data)
			return 200, `<ChangeResourceRecordSetsResponse/>`
		}
		return 400, `unexpected`
	}
	p := &route53DNS{client: clientFor(handler), accessKey: "ak", secretKey: "sk", region: "us-east-1"}
	if err := p.UpsertRecord(context.Background(), "connect.example.test", "A", "203.0.113.10", 600); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	var parsed struct {
		Action string `xml:"ChangeBatch>Changes>Change>Action"`
		Name   string `xml:"ChangeBatch>Changes>Change>ResourceRecordSet>Name"`
		Type   string `xml:"ChangeBatch>Changes>Change>ResourceRecordSet>Type"`
		Value  string `xml:"ChangeBatch>Changes>Change>ResourceRecordSet>ResourceRecords>ResourceRecord>Value"`
		TTL    int    `xml:"ChangeBatch>Changes>Change>ResourceRecordSet>TTL"`
	}
	if err := xml.Unmarshal([]byte(body), &parsed); err != nil {
		t.Fatalf("parse rrset XML: %v (%s)", err, body)
	}
	if parsed.Action != "UPSERT" || parsed.Name != "connect.example.test." || parsed.Type != "A" || parsed.Value != "203.0.113.10" {
		t.Fatalf("rrset = %+v", parsed)
	}
}
