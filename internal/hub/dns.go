package hub

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// DNSProvider creates and removes the TXT records used for ACME DNS-01.
type DNSProvider interface {
	Present(ctx context.Context, fqdn, value string) error
	Cleanup(ctx context.Context, fqdn, value string) error
}

// DNSRecordManager creates or updates an address record (A/AAAA) so the
// console can maintain connect.<domain> and *.<domain> with the same cloud
// account that is used for ACME DNS-01. All built-in providers implement it.
type DNSRecordManager interface {
	UpsertRecord(ctx context.Context, fqdn, rtype, value string, ttl int) error
}

func newDNSProvider(cfg ACMEConfig, client *http.Client) (DNSProvider, error) {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	switch cfg.Provider {
	case "tencentcloud":
		return &tencentDNS{client: client, secretID: cfg.TencentSecretID, secretKey: cfg.TencentSecretKey}, nil
	case "cloudflare":
		return &cloudflareDNS{client: client, token: cfg.CloudflareToken}, nil
	case "aliyun":
		return &aliyunDNS{client: client, accessKey: cfg.AliyunAccessKeyID, secret: cfg.AliyunAccessKeySecret}, nil
	case "huawei":
		return &huaweiDNS{client: client, accessKey: cfg.HuaweiAccessKey, secretKey: cfg.HuaweiSecretKey, projectID: cfg.HuaweiProjectID}, nil
	case "route53":
		return &route53DNS{client: client, accessKey: cfg.Route53AccessKey, secretKey: cfg.Route53SecretKey, region: cfg.Route53Region}, nil
	case "hook":
		return &hookDNS{command: cfg.HookCommand}, nil
	default:
		return nil, fmt.Errorf("不支持的 DNS 服务商 %q", cfg.Provider)
	}
}

// httpJSON performs a request and returns status and body.
func httpJSON(ctx context.Context, client *http.Client, method, rawURL string, headers map[string]string, body []byte) (int, []byte, error) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, rdr)
	if err != nil {
		return 0, nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if body != nil && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, data, nil
}

// zoneCandidates returns fqdn and each parent domain, longest first.
func zoneCandidates(fqdn string) []string {
	fqdn = strings.TrimSuffix(strings.ToLower(fqdn), ".")
	labels := strings.Split(fqdn, ".")
	var out []string
	for i := 0; i < len(labels)-1; i++ {
		out = append(out, strings.Join(labels[i:], "."))
	}
	return out
}

func splitZone(fqdn, zone string) (string, error) {
	fqdn = strings.TrimSuffix(strings.ToLower(fqdn), ".")
	if fqdn == zone {
		return "", errors.New("TXT 记录名不能等于托管域名")
	}
	if !strings.HasSuffix(fqdn, "."+zone) {
		return "", fmt.Errorf("%s 不在托管域名 %s 下", fqdn, zone)
	}
	return strings.TrimSuffix(fqdn, "."+zone), nil
}

// ---------- custom hook ----------

type hookDNS struct{ command string }

func (h *hookDNS) run(ctx context.Context, action, fqdn, value, rtype string) error {
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, "sh", "-c", h.command)
	cmd.Env = append(cmd.Environ(),
		"T3HARBOR_DNS_ACTION="+action,
		"T3HARBOR_DNS_FQDN="+fqdn,
		"T3HARBOR_DNS_VALUE="+value,
		"T3HARBOR_DNS_TYPE="+rtype,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("DNS hook %s 失败：%v：%s", action, err, truncate(strings.TrimSpace(string(out)), 300))
	}
	return nil
}

func (h *hookDNS) Present(ctx context.Context, fqdn, value string) error {
	return h.run(ctx, "present", fqdn, value, "TXT")
}

func (h *hookDNS) Cleanup(ctx context.Context, fqdn, value string) error {
	return h.run(ctx, "cleanup", fqdn, value, "TXT")
}

// UpsertRecord calls the hook with action "upsert" and T3HARBOR_DNS_TYPE set
// to the record type (A or AAAA).
func (h *hookDNS) UpsertRecord(ctx context.Context, fqdn, rtype, value string, _ int) error {
	return h.run(ctx, "upsert", fqdn, value, rtype)
}

// ---------- Tencent Cloud DNSPod (TC3-HMAC-SHA256) ----------

type tencentDNS struct {
	client              *http.Client
	secretID, secretKey string
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

func (p *tencentDNS) call(ctx context.Context, action string, payload map[string]any) (map[string]json.RawMessage, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	date := time.Unix(time.Now().Unix(), 0).UTC().Format("2006-01-02")
	host := "dnspod.tencentcloudapi.com"
	canonicalHeaders := "content-type:application/json\nhost:" + host + "\n"
	signedHeaders := "content-type;host"
	canonicalRequest := "POST\n/\n\n" + canonicalHeaders + "\n" + signedHeaders + "\n" + sha256Hex(body)
	scope := date + "/dnspod/tc3_request"
	stringToSign := "TC3-HMAC-SHA256\n" + ts + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))
	secretDate := hmacSHA256([]byte("TC3"+p.secretKey), date)
	secretService := hmacSHA256(secretDate, "dnspod")
	secretSigning := hmacSHA256(secretService, "tc3_request")
	signature := hex.EncodeToString(hmacSHA256(secretSigning, stringToSign))
	auth := fmt.Sprintf("TC3-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s", p.secretID, scope, signedHeaders, signature)
	headers := map[string]string{
		"Authorization":  auth,
		"Content-Type":   "application/json",
		"Host":           host,
		"X-TC-Action":    action,
		"X-TC-Timestamp": ts,
		"X-TC-Version":   "2021-03-23",
		"X-TC-Region":    "ap-guangzhou",
	}
	status, data, err := httpJSON(ctx, p.client, http.MethodPost, "https://"+host, headers, body)
	if err != nil {
		return nil, err
	}
	var env struct {
		Response map[string]json.RawMessage `json:"Response"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("DNSPod 返回无法解析（HTTP %d）", status)
	}
	if errRaw, ok := env.Response["Error"]; ok {
		var e struct {
			Code    string `json:"Code"`
			Message string `json:"Message"`
		}
		_ = json.Unmarshal(errRaw, &e)
		return env.Response, &dnsAPIError{Code: e.Code, Message: e.Message}
	}
	if status >= 400 {
		return env.Response, fmt.Errorf("DNSPod HTTP %d", status)
	}
	return env.Response, nil
}

type dnsAPIError struct {
	Code, Message string
}

func (e *dnsAPIError) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

func isTencentNotFound(err error) bool {
	var ae *dnsAPIError
	if !errors.As(err, &ae) {
		return false
	}
	c := strings.ToLower(ae.Code)
	return strings.Contains(c, "notexist") || strings.Contains(c, "nodata") || strings.Contains(c, "resourcenotfound")
}

func (p *tencentDNS) findZone(ctx context.Context, fqdn string) (string, error) {
	var lastErr error
	for _, zone := range zoneCandidates(fqdn) {
		_, err := p.call(ctx, "DescribeRecordList", map[string]any{"Domain": zone, "Limit": 1})
		if err == nil {
			return zone, nil
		}
		if isTencentNotFound(err) {
			lastErr = err
			continue
		}
		return "", err
	}
	if lastErr != nil {
		return "", fmt.Errorf("找不到 %s 的托管域名：%v", fqdn, lastErr)
	}
	return "", fmt.Errorf("找不到 %s 的托管域名", fqdn)
}

func (p *tencentDNS) Present(ctx context.Context, fqdn, value string) error {
	zone, err := p.findZone(ctx, fqdn)
	if err != nil {
		return err
	}
	sub, err := splitZone(fqdn, zone)
	if err != nil {
		return err
	}
	_, err = p.call(ctx, "CreateRecord", map[string]any{
		"Domain": zone, "SubDomain": sub, "RecordType": "TXT", "RecordLine": "默认", "Value": value, "TTL": 600,
	})
	return err
}

func (p *tencentDNS) Cleanup(ctx context.Context, fqdn, value string) error {
	zone, err := p.findZone(ctx, fqdn)
	if err != nil {
		return err
	}
	sub, err := splitZone(fqdn, zone)
	if err != nil {
		return err
	}
	resp, err := p.call(ctx, "DescribeRecordList", map[string]any{"Domain": zone, "Subdomain": sub, "RecordType": "TXT", "Limit": 100})
	if err != nil {
		if isTencentNotFound(err) {
			return nil
		}
		return err
	}
	var list []struct {
		RecordID int64  `json:"RecordId"`
		Value    string `json:"Value"`
	}
	_ = json.Unmarshal(resp["RecordList"], &list)
	for _, rec := range list {
		if strings.Trim(rec.Value, `"`) == value {
			if _, err := p.call(ctx, "DeleteRecord", map[string]any{"Domain": zone, "RecordId": rec.RecordID}); err != nil && !isTencentNotFound(err) {
				return err
			}
		}
	}
	return nil
}

// UpsertRecord creates or updates the A/AAAA record for fqdn.
func (p *tencentDNS) UpsertRecord(ctx context.Context, fqdn, rtype, value string, ttl int) error {
	zone, err := p.findZone(ctx, fqdn)
	if err != nil {
		return err
	}
	sub, err := splitZone(fqdn, zone)
	if err != nil {
		return err
	}
	resp, err := p.call(ctx, "DescribeRecordList", map[string]any{
		"Domain": zone, "Subdomain": sub, "RecordType": rtype, "Limit": 200,
	})
	if err != nil && !isTencentNotFound(err) {
		return err
	}
	var list []struct {
		RecordID int64  `json:"RecordId"`
		Value    string `json:"Value"`
	}
	if err == nil {
		_ = json.Unmarshal(resp["RecordList"], &list)
	}
	if len(list) == 0 {
		_, err = p.call(ctx, "CreateRecord", map[string]any{
			"Domain": zone, "SubDomain": sub, "RecordType": rtype, "RecordLine": "默认", "Value": value, "TTL": ttl,
		})
		return err
	}
	first := list[0]
	if strings.TrimSpace(first.Value) != value {
		if _, err := p.call(ctx, "ModifyRecord", map[string]any{
			"Domain": zone, "RecordId": first.RecordID, "SubDomain": sub, "RecordType": rtype,
			"RecordLine": "默认", "Value": value, "TTL": ttl,
		}); err != nil {
			return err
		}
	}
	for _, extra := range list[1:] {
		if _, err := p.call(ctx, "DeleteRecord", map[string]any{"Domain": zone, "RecordId": extra.RecordID}); err != nil && !isTencentNotFound(err) {
			return err
		}
	}
	return nil
}

// ---------- Cloudflare ----------

type cloudflareDNS struct {
	client *http.Client
	token  string
}

type cfEnvelope struct {
	Success bool `json:"success"`
	Errors  []struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
	Result json.RawMessage `json:"result"`
}

func (p *cloudflareDNS) call(ctx context.Context, method, path string, body any) (json.RawMessage, error) {
	var data []byte
	if body != nil {
		data, _ = json.Marshal(body)
	}
	headers := map[string]string{"Authorization": "Bearer " + p.token}
	status, resp, err := httpJSON(ctx, p.client, method, "https://api.cloudflare.com/client/v4"+path, headers, data)
	if err != nil {
		return nil, err
	}
	var env cfEnvelope
	if err := json.Unmarshal(resp, &env); err != nil {
		return nil, fmt.Errorf("Cloudflare 返回无法解析（HTTP %d）", status)
	}
	if !env.Success || status >= 400 {
		if len(env.Errors) > 0 {
			return nil, fmt.Errorf("Cloudflare %d: %s", env.Errors[0].Code, env.Errors[0].Message)
		}
		return nil, fmt.Errorf("Cloudflare HTTP %d", status)
	}
	return env.Result, nil
}

func (p *cloudflareDNS) findZone(ctx context.Context, fqdn string) (string, error) {
	for _, zone := range zoneCandidates(fqdn) {
		res, err := p.call(ctx, http.MethodGet, "/zones?status=active&per_page=1&name="+url.QueryEscape(zone), nil)
		if err != nil {
			return "", err
		}
		var zones []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		_ = json.Unmarshal(res, &zones)
		if len(zones) > 0 && strings.EqualFold(zones[0].Name, zone) {
			return zones[0].ID, nil
		}
	}
	return "", fmt.Errorf("找不到 %s 的 Cloudflare 托管域名", fqdn)
}

func (p *cloudflareDNS) Present(ctx context.Context, fqdn, value string) error {
	zoneID, err := p.findZone(ctx, fqdn)
	if err != nil {
		return err
	}
	_, err = p.call(ctx, http.MethodPost, "/zones/"+zoneID+"/dns_records", map[string]any{
		"type": "TXT", "name": fqdn, "content": value, "ttl": 120,
	})
	return err
}

func (p *cloudflareDNS) Cleanup(ctx context.Context, fqdn, value string) error {
	zoneID, err := p.findZone(ctx, fqdn)
	if err != nil {
		return err
	}
	res, err := p.call(ctx, http.MethodGet, "/zones/"+zoneID+"/dns_records?type=TXT&name="+url.QueryEscape(fqdn)+"&per_page=100", nil)
	if err != nil {
		return err
	}
	var records []struct {
		ID      string `json:"id"`
		Content string `json:"content"`
	}
	_ = json.Unmarshal(res, &records)
	for _, rec := range records {
		if rec.Content == value || strings.Trim(rec.Content, `"`) == value {
			if _, err := p.call(ctx, http.MethodDelete, "/zones/"+zoneID+"/dns_records/"+rec.ID, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// UpsertRecord creates or updates the A/AAAA record for fqdn.
func (p *cloudflareDNS) UpsertRecord(ctx context.Context, fqdn, rtype, value string, ttl int) error {
	zoneID, err := p.findZone(ctx, fqdn)
	if err != nil {
		return err
	}
	res, err := p.call(ctx, http.MethodGet, "/zones/"+zoneID+"/dns_records?type="+url.QueryEscape(rtype)+"&name="+url.QueryEscape(fqdn)+"&per_page=100", nil)
	if err != nil {
		return err
	}
	var records []struct {
		ID      string `json:"id"`
		Content string `json:"content"`
	}
	_ = json.Unmarshal(res, &records)
	body := map[string]any{"type": rtype, "name": fqdn, "content": value, "ttl": ttl, "proxied": false}
	if len(records) == 0 {
		_, err = p.call(ctx, http.MethodPost, "/zones/"+zoneID+"/dns_records", body)
		return err
	}
	if _, err := p.call(ctx, http.MethodPut, "/zones/"+zoneID+"/dns_records/"+records[0].ID, body); err != nil {
		return err
	}
	for _, extra := range records[1:] {
		if _, err := p.call(ctx, http.MethodDelete, "/zones/"+zoneID+"/dns_records/"+extra.ID, nil); err != nil {
			return err
		}
	}
	return nil
}

// ---------- Aliyun Alidns (RPC, HMAC-SHA1) ----------

type aliyunDNS struct {
	client            *http.Client
	accessKey, secret string
}

func percentEncode(s string) string {
	e := url.QueryEscape(s)
	e = strings.ReplaceAll(e, "+", "%20")
	e = strings.ReplaceAll(e, "*", "%2A")
	e = strings.ReplaceAll(e, "%7E", "~")
	return e
}

func (p *aliyunDNS) call(ctx context.Context, action string, params map[string]string) (map[string]any, error) {
	all := map[string]string{
		"Format":           "JSON",
		"Version":          "2015-01-09",
		"AccessKeyId":      p.accessKey,
		"SignatureMethod":  "HMAC-SHA1",
		"Timestamp":        time.Now().UTC().Format("2006-01-02T15:04:05Z"),
		"SignatureVersion": "1.0",
		"SignatureNonce":   randomToken(16),
		"Action":           action,
	}
	for k, v := range params {
		all[k] = v
	}
	keys := make([]string, 0, len(all))
	for k := range all {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var pairs []string
	for _, k := range keys {
		pairs = append(pairs, percentEncode(k)+"="+percentEncode(all[k]))
	}
	canonical := strings.Join(pairs, "&")
	stringToSign := "POST&" + percentEncode("/") + "&" + percentEncode(canonical)
	mac := hmac.New(sha1.New, []byte(p.secret+"&"))
	mac.Write([]byte(stringToSign))
	all["Signature"] = base64.StdEncoding.EncodeToString(mac.Sum(nil))

	form := url.Values{}
	for k, v := range all {
		form.Set(k, v)
	}
	headers := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
	status, data, err := httpJSON(ctx, p.client, http.MethodPost, "https://alidns.aliyuncs.com/", headers, []byte(form.Encode()))
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("阿里云 DNS 返回无法解析（HTTP %d）", status)
	}
	if status >= 400 {
		code, _ := out["Code"].(string)
		msg, _ := out["Message"].(string)
		return out, &dnsAPIError{Code: code, Message: msg}
	}
	return out, nil
}

func (p *aliyunDNS) findZone(ctx context.Context, fqdn string) (string, error) {
	var lastErr error
	for _, zone := range zoneCandidates(fqdn) {
		_, err := p.call(ctx, "DescribeDomainRecords", map[string]string{"DomainName": zone, "PageSize": "1"})
		if err == nil {
			return zone, nil
		}
		var ae *dnsAPIError
		if errors.As(err, &ae) && (strings.Contains(ae.Code, "NoExist") || strings.Contains(ae.Code, "NotFound") || strings.Contains(ae.Code, "InvalidDomainName")) {
			lastErr = err
			continue
		}
		return "", err
	}
	return "", fmt.Errorf("找不到 %s 的阿里云托管域名：%v", fqdn, lastErr)
}

func (p *aliyunDNS) Present(ctx context.Context, fqdn, value string) error {
	zone, err := p.findZone(ctx, fqdn)
	if err != nil {
		return err
	}
	sub, err := splitZone(fqdn, zone)
	if err != nil {
		return err
	}
	_, err = p.call(ctx, "AddDomainRecord", map[string]string{
		"DomainName": zone, "RR": sub, "Type": "TXT", "Value": value, "TTL": "600",
	})
	return err
}

func (p *aliyunDNS) Cleanup(ctx context.Context, fqdn, value string) error {
	zone, err := p.findZone(ctx, fqdn)
	if err != nil {
		return err
	}
	sub, err := splitZone(fqdn, zone)
	if err != nil {
		return err
	}
	out, err := p.call(ctx, "DescribeDomainRecords", map[string]string{
		"DomainName": zone, "RRKeyWord": sub, "TypeKeyWord": "TXT", "PageSize": "500",
	})
	if err != nil {
		var ae *dnsAPIError
		if errors.As(err, &ae) && (strings.Contains(ae.Code, "NoExist") || strings.Contains(ae.Code, "NotFound")) {
			return nil
		}
		return err
	}
	list, _ := out["DomainRecords"].(map[string]any)
	records, _ := list["Record"].([]any)
	for _, item := range records {
		rec, _ := item.(map[string]any)
		recValue, _ := rec["Value"].(string)
		if strings.Trim(recValue, `"`) != value {
			continue
		}
		id, _ := rec["RecordId"].(string)
		if _, err := p.call(ctx, "DeleteDomainRecord", map[string]string{"RecordId": id}); err != nil {
			var ae *dnsAPIError
			if errors.As(err, &ae) && strings.Contains(ae.Code, "NotFound") {
				continue
			}
			return err
		}
	}
	return nil
}

// UpsertRecord creates or updates the A/AAAA record for fqdn.
func (p *aliyunDNS) UpsertRecord(ctx context.Context, fqdn, rtype, value string, ttl int) error {
	zone, err := p.findZone(ctx, fqdn)
	if err != nil {
		return err
	}
	sub, err := splitZone(fqdn, zone)
	if err != nil {
		return err
	}
	out, err := p.call(ctx, "DescribeDomainRecords", map[string]string{
		"DomainName": zone, "RRKeyWord": sub, "TypeKeyWord": rtype, "PageSize": "500",
	})
	if err != nil {
		return err
	}
	var ids []string
	list, _ := out["DomainRecords"].(map[string]any)
	records, _ := list["Record"].([]any)
	for _, item := range records {
		rec, _ := item.(map[string]any)
		rr, _ := rec["RR"].(string)
		typ, _ := rec["Type"].(string)
		if !strings.EqualFold(rr, sub) || !strings.EqualFold(typ, rtype) {
			continue
		}
		id, _ := rec["RecordId"].(string)
		if id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		_, err = p.call(ctx, "AddDomainRecord", map[string]string{
			"DomainName": zone, "RR": sub, "Type": rtype, "Value": value, "TTL": strconv.Itoa(ttl),
		})
		return err
	}
	if _, err := p.call(ctx, "UpdateDomainRecord", map[string]string{
		"RecordId": ids[0], "RR": sub, "Type": rtype, "Value": value, "TTL": strconv.Itoa(ttl),
	}); err != nil {
		return err
	}
	for _, id := range ids[1:] {
		if _, err := p.call(ctx, "DeleteDomainRecord", map[string]string{"RecordId": id}); err != nil {
			return err
		}
	}
	return nil
}

// ---------- Huawei Cloud DNS (SDK-HMAC-SHA256) ----------

type huaweiDNS struct {
	client               *http.Client
	accessKey, secretKey string
	// projectID is only needed for Huawei Cloud sub-project (enterprise
	// project) scenarios; regular accounts omit the X-Project-Id header.
	projectID string
}

func (p *huaweiDNS) call(ctx context.Context, method, path string, query url.Values, body []byte) (int, []byte, error) {
	host := "dns.myhuaweicloud.com"
	base := "https://" + host + path
	if len(query) > 0 {
		base += "?" + query.Encode()
	}
	uri := path
	if len(query) > 0 {
		// Canonical query must be sorted and percent-encoded the same way it is sent.
		uri += "?" + canonicalQuery(query)
	}
	xDate := time.Now().UTC().Format("20060102T150405Z")
	payloadHash := sha256Hex(body)
	canonicalHeaders := "host:" + host + "\n" + "x-sdk-date:" + xDate + "\n"
	signedHeaders := "host;x-sdk-date"
	canonicalRequest := method + "\n" + uri + "\n\n" + canonicalHeaders + "\n" + signedHeaders + "\n" + payloadHash
	stringToSign := "SDK-HMAC-SHA256\n" + xDate + "\n" + sha256Hex([]byte(canonicalRequest))
	signature := hex.EncodeToString(hmacSHA256([]byte(p.secretKey), stringToSign))
	auth := fmt.Sprintf("SDK-HMAC-SHA256 Access=%s, SignedHeaders=%s, Signature=%s", p.accessKey, signedHeaders, signature)
	headers := map[string]string{
		"Host":          host,
		"X-Sdk-Date":    xDate,
		"Authorization": auth,
		"Content-Type":  "application/json",
	}
	if p.projectID != "" {
		headers["X-Project-Id"] = p.projectID
	}
	return httpJSON(ctx, p.client, method, base, headers, body)
}

func canonicalQuery(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vals := append([]string(nil), q[k]...)
		sort.Strings(vals)
		for _, v := range vals {
			parts = append(parts, percentEncode(k)+"="+percentEncode(v))
		}
	}
	return strings.Join(parts, "&")
}

func (p *huaweiDNS) findZone(ctx context.Context, fqdn string) (string, error) {
	for _, zone := range zoneCandidates(fqdn) {
		q := url.Values{}
		q.Set("name", zone+".")
		q.Set("zone_type", "public")
		q.Set("limit", "1")
		status, data, err := p.call(ctx, http.MethodGet, "/v2/zones", q, nil)
		if err != nil {
			return "", err
		}
		if status >= 400 {
			continue
		}
		var out struct {
			Zones []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"zones"`
		}
		_ = json.Unmarshal(data, &out)
		if len(out.Zones) > 0 && strings.EqualFold(strings.TrimSuffix(out.Zones[0].Name, "."), zone) {
			return out.Zones[0].ID, nil
		}
	}
	return "", fmt.Errorf("找不到 %s 的华为云托管域名", fqdn)
}

func (p *huaweiDNS) Present(ctx context.Context, fqdn, value string) error {
	zoneID, err := p.findZone(ctx, fqdn)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{
		"name": fqdn + ".", "type": "TXT", "ttl": 300, "records": []string{`"` + value + `"`},
	})
	status, data, err := p.call(ctx, http.MethodPost, "/v2/zones/"+zoneID+"/recordsets", nil, body)
	if err != nil {
		return err
	}
	if status >= 400 {
		return fmt.Errorf("华为云 DNS HTTP %d: %s", status, truncate(string(data), 200))
	}
	return nil
}

func (p *huaweiDNS) Cleanup(ctx context.Context, fqdn, value string) error {
	zoneID, err := p.findZone(ctx, fqdn)
	if err != nil {
		return err
	}
	q := url.Values{}
	q.Set("name", fqdn+".")
	q.Set("type", "TXT")
	status, data, err := p.call(ctx, http.MethodGet, "/v2/zones/"+zoneID+"/recordsets", q, nil)
	if err != nil {
		return err
	}
	if status >= 400 {
		return nil
	}
	var out struct {
		Recordsets []struct {
			ID      string   `json:"id"`
			Records []string `json:"records"`
		} `json:"recordsets"`
	}
	_ = json.Unmarshal(data, &out)
	for _, rs := range out.Recordsets {
		match := false
		for _, r := range rs.Records {
			if strings.Trim(r, `"`) == value {
				match = true
			}
		}
		if match {
			if _, _, err := p.call(ctx, http.MethodDelete, "/v2/zones/"+zoneID+"/recordsets/"+rs.ID, nil, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// UpsertRecord creates or updates the A/AAAA record set for fqdn.
func (p *huaweiDNS) UpsertRecord(ctx context.Context, fqdn, rtype, value string, ttl int) error {
	zoneID, err := p.findZone(ctx, fqdn)
	if err != nil {
		return err
	}
	q := url.Values{}
	q.Set("name", fqdn+".")
	q.Set("type", rtype)
	status, data, err := p.call(ctx, http.MethodGet, "/v2/zones/"+zoneID+"/recordsets", q, nil)
	if err != nil {
		return err
	}
	if status >= 400 {
		return fmt.Errorf("华为云 DNS HTTP %d: %s", status, truncate(string(data), 200))
	}
	var out struct {
		Recordsets []struct {
			ID string `json:"id"`
		} `json:"recordsets"`
	}
	_ = json.Unmarshal(data, &out)
	body, _ := json.Marshal(map[string]any{
		"name": fqdn + ".", "type": rtype, "ttl": ttl, "records": []string{value},
	})
	if len(out.Recordsets) == 0 {
		status, data, err := p.call(ctx, http.MethodPost, "/v2/zones/"+zoneID+"/recordsets", nil, body)
		if err != nil {
			return err
		}
		if status >= 400 {
			return fmt.Errorf("华为云 DNS HTTP %d: %s", status, truncate(string(data), 200))
		}
		return nil
	}
	status, data, err = p.call(ctx, http.MethodPut, "/v2/zones/"+zoneID+"/recordsets/"+out.Recordsets[0].ID, nil, body)
	if err != nil {
		return err
	}
	if status >= 400 {
		return fmt.Errorf("华为云 DNS HTTP %d: %s", status, truncate(string(data), 200))
	}
	for _, extra := range out.Recordsets[1:] {
		st, d, err := p.call(ctx, http.MethodDelete, "/v2/zones/"+zoneID+"/recordsets/"+extra.ID, nil, nil)
		if err != nil {
			return err
		}
		if st >= 400 {
			return fmt.Errorf("华为云 DNS HTTP %d: %s", st, truncate(string(d), 200))
		}
	}
	return nil
}

// ---------- AWS Route 53 (SigV4) ----------

type route53DNS struct {
	client                       *http.Client
	accessKey, secretKey, region string
}

func (p *route53DNS) sign(req *http.Request, body []byte) {
	region := p.region
	if region == "" {
		region = "us-east-1"
	}
	amzDate := time.Now().UTC().Format("20060102T150405Z")
	date := amzDate[:8]
	host := req.URL.Host
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("Host", host)
	payloadHash := sha256Hex(body)
	canonicalHeaders := "host:" + host + "\nx-amz-date:" + amzDate + "\n"
	signedHeaders := "host;x-amz-date"
	canonicalRequest := req.Method + "\n" + req.URL.EscapedPath() + "\n" + req.URL.Query().Encode() + "\n" + canonicalHeaders + "\n" + signedHeaders + "\n" + payloadHash
	scope := date + "/" + region + "/route53/aws4_request"
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))
	kDate := hmacSHA256([]byte("AWS4"+p.secretKey), date)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, "route53")
	kSigning := hmacSHA256(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))
	req.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s", p.accessKey, scope, signedHeaders, signature))
}

func (p *route53DNS) do(ctx context.Context, method, pathAndQuery string, body []byte) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, "https://route53.amazonaws.com"+pathAndQuery, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/xml")
	}
	p.sign(req, body)
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return resp.StatusCode, data, nil
}

func (p *route53DNS) findZone(ctx context.Context, fqdn string) (string, error) {
	for _, zone := range zoneCandidates(fqdn) {
		status, data, err := p.do(ctx, http.MethodGet, "/2013-04-01/hostedzone?dnsname="+url.QueryEscape(zone+".")+"&maxitems=1", nil)
		if err != nil {
			return "", err
		}
		if status >= 400 {
			return "", fmt.Errorf("Route 53 HTTP %d: %s", status, truncate(string(data), 200))
		}
		var out struct {
			HostedZones []struct {
				ID   string `xml:"Id"`
				Name string `xml:"Name"`
			} `xml:"HostedZones>HostedZone"`
		}
		if err := xml.Unmarshal(data, &out); err != nil {
			return "", err
		}
		for _, hz := range out.HostedZones {
			if strings.EqualFold(strings.TrimSuffix(hz.Name, "."), zone) {
				id := strings.TrimPrefix(hz.ID, "/hostedzone/")
				return id, nil
			}
		}
	}
	return "", fmt.Errorf("找不到 %s 的 Route 53 托管区域", fqdn)
}

type r53Values struct {
	ResourceRecords []struct {
		Value string `xml:"Value"`
	} `xml:"ResourceRecords>ResourceRecord"`
}

func (p *route53DNS) currentTXT(ctx context.Context, zoneID, fqdn string) ([]string, error) {
	status, data, err := p.do(ctx, http.MethodGet, "/2013-04-01/hostedzone/"+zoneID+"/rrset?name="+url.QueryEscape(fqdn+".")+"&type=TXT&maxitems=1", nil)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, nil
	}
	if status >= 400 {
		return nil, fmt.Errorf("Route 53 HTTP %d: %s", status, truncate(string(data), 200))
	}
	var out struct {
		Sets []r53Values `xml:"ResourceRecordSets>ResourceRecordSet"`
	}
	if err := xml.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	var values []string
	for _, set := range out.Sets {
		for _, rr := range set.ResourceRecords {
			values = append(values, strings.Trim(rr.Value, `"`))
		}
	}
	return values, nil
}

func (p *route53DNS) change(ctx context.Context, zoneID, action, fqdn string, values []string) error {
	if len(values) == 0 {
		return nil
	}
	var recs strings.Builder
	for _, v := range values {
		fmt.Fprintf(&recs, "<ResourceRecord><Value>%s</Value></ResourceRecord>", xmlEscape(`"`+v+`"`))
	}
	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><ChangeResourceRecordSetsRequest xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><ChangeBatch><Changes><Change><Action>%s</Action><ResourceRecordSet><Name>%s</Name><Type>TXT</Type><TTL>300</TTL><ResourceRecords>%s</ResourceRecords></ResourceRecordSet></Change></Changes></ChangeBatch></ChangeResourceRecordSetsRequest>`,
		action, xmlEscape(fqdn+"."), recs.String())
	status, data, err := p.do(ctx, http.MethodPost, "/2013-04-01/hostedzone/"+zoneID+"/rrset/", []byte(body))
	if err != nil {
		return err
	}
	if status >= 400 {
		return fmt.Errorf("Route 53 HTTP %d: %s", status, truncate(string(data), 200))
	}
	return nil
}

func (p *route53DNS) Present(ctx context.Context, fqdn, value string) error {
	zoneID, err := p.findZone(ctx, fqdn)
	if err != nil {
		return err
	}
	cur, err := p.currentTXT(ctx, zoneID, fqdn)
	if err != nil {
		return err
	}
	for _, v := range cur {
		if v == value {
			return nil
		}
	}
	return p.change(ctx, zoneID, "UPSERT", fqdn, append(cur, value))
}

func (p *route53DNS) Cleanup(ctx context.Context, fqdn, value string) error {
	zoneID, err := p.findZone(ctx, fqdn)
	if err != nil {
		return err
	}
	cur, err := p.currentTXT(ctx, zoneID, fqdn)
	if err != nil {
		return err
	}
	var remaining []string
	found := false
	for _, v := range cur {
		if v == value {
			found = true
			continue
		}
		remaining = append(remaining, v)
	}
	if !found {
		return nil
	}
	action := "UPSERT"
	if len(remaining) == 0 {
		action = "DELETE"
		remaining = []string{value}
	}
	return p.change(ctx, zoneID, action, fqdn, remaining)
}

// UpsertRecord replaces the A/AAAA record set for fqdn with a single value.
func (p *route53DNS) UpsertRecord(ctx context.Context, fqdn, rtype, value string, ttl int) error {
	zoneID, err := p.findZone(ctx, fqdn)
	if err != nil {
		return err
	}
	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><ChangeResourceRecordSetsRequest xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><ChangeBatch><Changes><Change><Action>UPSERT</Action><ResourceRecordSet><Name>%s</Name><Type>%s</Type><TTL>%d</TTL><ResourceRecords><ResourceRecord><Value>%s</Value></ResourceRecord></ResourceRecords></ResourceRecordSet></Change></Changes></ChangeBatch></ChangeResourceRecordSetsRequest>`,
		xmlEscape(fqdn+"."), rtype, ttl, value)
	status, data, err := p.do(ctx, http.MethodPost, "/2013-04-01/hostedzone/"+zoneID+"/rrset/", []byte(body))
	if err != nil {
		return err
	}
	if status >= 400 {
		return fmt.Errorf("Route 53 HTTP %d: %s", status, truncate(string(data), 200))
	}
	return nil
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
