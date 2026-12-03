package prober

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/rule"
)

type tcAPIError struct {
	Code    string `json:"Code"`
	Message string `json:"Message"`
}

func (e *tcAPIError) Error() string {
	return fmt.Sprintf("tencentcloud %s: %s", e.Code, e.Message)
}

func isTCAuthError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "authfailure.")
}

func hmacSHA256Bytes(key []byte, msg string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(msg))
	return mac.Sum(nil)
}

func tc3Post(ctx context.Context, hc *http.Client, service, version, action, region, ak, sk, token string, payload any, out any) error {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	host := service + ".tencentcloudapi.com"
	now := time.Now().UTC()
	ts := strconv.FormatInt(now.Unix(), 10)
	date := now.Format("2006-01-02")

	payloadHash := sha256.Sum256(bodyBytes)
	canonicalHeaders := fmt.Sprintf("content-type:application/json; charset=utf-8\nhost:%s\nx-tc-action:%s\n", host, strings.ToLower(action))
	signedHeaders := "content-type;host;x-tc-action"
	canonicalRequest := strings.Join([]string{
		http.MethodPost,
		"/",
		"",
		canonicalHeaders,
		signedHeaders,
		hex.EncodeToString(payloadHash[:]),
	}, "\n")

	crHash := sha256.Sum256([]byte(canonicalRequest))
	credentialScope := fmt.Sprintf("%s/%s/tc3_request", date, service)
	stringToSign := strings.Join([]string{
		"TC3-HMAC-SHA256",
		ts,
		credentialScope,
		hex.EncodeToString(crHash[:]),
	}, "\n")

	secretDate := hmacSHA256Bytes([]byte("TC3"+sk), date)
	secretService := hmacSHA256Bytes(secretDate, service)
	secretSigning := hmacSHA256Bytes(secretService, "tc3_request")
	signature := hex.EncodeToString(hmacSHA256Bytes(secretSigning, stringToSign))
	authHeader := fmt.Sprintf("TC3-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s", ak, credentialScope, signedHeaders, signature)

	cctx, cancel := context.WithTimeout(ctx, cloudCallTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, "https://"+host+"/", bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Host", host)
	req.Header.Set("X-TC-Action", action)
	req.Header.Set("X-TC-Version", version)
	req.Header.Set("X-TC-Timestamp", ts)
	if region != "" {
		req.Header.Set("X-TC-Region", region)
	}
	if token != "" {
		req.Header.Set("X-TC-Token", token)
	}

	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("tencentcloud %s HTTP %d", service, resp.StatusCode)
	}
	var env struct {
		Response json.RawMessage `json:"Response"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return err
	}
	var errCheck struct {
		Error *tcAPIError `json:"Error"`
	}
	if json.Unmarshal(env.Response, &errCheck) == nil && errCheck.Error != nil && errCheck.Error.Code != "" {
		return errCheck.Error
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(env.Response, out)
}

func probeTencentCloud(ctx context.Context, chain *dialer.Chain, task nodeapi.ProbeTask, ps *rule.ProbeSet) (nodeapi.ProbeResult, error) {
	resource := task.Resource
	ak := strings.TrimSpace(resource.Username)
	sk := strings.TrimSpace(resource.Password)
	secToken := extraStr(resource.Extra, "session_token")
	if ak == "" || sk == "" {
		return nodeapi.ProbeResult{Valid: false, InvalidError: "missing Tencent Cloud SecretId or SecretKey"}, nil
	}
	defaultRegion := firstNonEmpty(extraStr(resource.Extra, "region"), "ap-guangzhou")
	hc := newChainHTTPClient(chain, cloudCallTimeout, false)

	began := time.Now()
	var caller struct {
		AccountId   string `json:"AccountId"`
		UserId      string `json:"UserId"`
		Arn         string `json:"Arn"`
		PrincipalId string `json:"PrincipalId"`
		Type        string `json:"Type"`
	}
	if err := tc3Post(ctx, hc, "sts", "2018-08-13", "GetCallerIdentity", defaultRegion, ak, sk, secToken, map[string]any{}, &caller); err != nil {
		if isTCAuthError(err) {
			return nodeapi.ProbeResult{Valid: false, InvalidError: err.Error()}, nil
		}
		return nodeapi.ProbeResult{}, err
	}

	res := nodeapi.ProbeResult{
		Valid: true,
		Identity: map[string]any{
			"provider":     "tencent-cloud",
			"account_id":   caller.AccountId,
			"user_id":      caller.UserId,
			"arn":          caller.Arn,
			"principal_id": caller.PrincipalId,
			"type":         caller.Type,
			"region":       defaultRegion,
		},
		Collectors: []nodeapi.CollectorReport{{
			Name:       "sts_identity",
			Status:     "ok",
			DurationMs: time.Since(began).Milliseconds(),
			Summary:    fmt.Sprintf("account=%s, arn=%s", caller.AccountId, caller.Arn),
		}},
	}

	netBegan := time.Now()
	netRep := nodeapi.CollectorReport{Name: "compute_network"}
	regions := []string{defaultRegion}
	var regOut struct {
		RegionSet []struct {
			Region string `json:"Region"`
		} `json:"RegionSet"`
	}
	if tc3Post(ctx, hc, "cvm", "2017-03-12", "DescribeRegions", "", ak, sk, secToken, map[string]any{}, &regOut) == nil {
		seen := map[string]bool{defaultRegion: true}
		for _, r := range regOut.RegionSet {
			if r.Region != "" && !seen[r.Region] && len(regions) < 6 {
				seen[r.Region] = true
				regions = append(regions, r.Region)
			}
		}
	}

	var firstErr error
	for _, region := range regions {
		if ctx.Err() != nil {
			break
		}
		var vpcOut struct {
			VpcSet []struct {
				VpcId     string `json:"VpcId"`
				VpcName   string `json:"VpcName"`
				CidrBlock string `json:"CidrBlock"`
			} `json:"VpcSet"`
		}
		if err := tc3Post(ctx, hc, "vpc", "2017-03-12", "DescribeVpcs", region, ak, sk, secToken, map[string]any{"Limit": "50"}, &vpcOut); err != nil {
			if firstErr == nil {
				firstErr = err
			}
		} else {
			for _, v := range vpcOut.VpcSet {
				if v.VpcId != "" {
					res.Networks = append(res.Networks, nodeapi.DiscoveredNetwork{
						Key:  fmt.Sprintf("vpc:tencent-cloud:%s:%s:%s", caller.AccountId, region, v.VpcId),
						Name: firstNonEmpty(v.VpcName, v.VpcId),
						CIDR: v.CidrBlock,
					})
				}
			}
		}

		var cvmOut struct {
			InstanceSet []struct {
				PublicIpAddresses   []string `json:"PublicIpAddresses"`
				PrivateIpAddresses  []string `json:"PrivateIpAddresses"`
				VirtualPrivateCloud struct {
					VpcId string `json:"VpcId"`
				} `json:"VirtualPrivateCloud"`
			} `json:"InstanceSet"`
		}
		if tc3Post(ctx, hc, "cvm", "2017-03-12", "DescribeInstances", region, ak, sk, secToken, map[string]any{"Limit": 100}, &cvmOut) == nil {
			for _, inst := range cvmOut.InstanceSet {
				vpcKey := ""
				if inst.VirtualPrivateCloud.VpcId != "" {
					vpcKey = fmt.Sprintf("vpc:tencent-cloud:%s:%s:%s", caller.AccountId, region, inst.VirtualPrivateCloud.VpcId)
				}
				var pubIP, privIP string
				if len(inst.PublicIpAddresses) > 0 {
					pubIP = inst.PublicIpAddresses[0]
				}
				if len(inst.PrivateIpAddresses) > 0 {
					privIP = inst.PrivateIpAddresses[0]
				}
				if pubIP != "" {
					res.Hosts = append(res.Hosts, nodeapi.DiscoveredHost{
						NetworkKey: "public",
						Target:     pubIP,
						Method:     "Tencent CVM",
						BridgeVPC:  vpcKey,
						BridgeIP:   privIP,
					})
				} else if privIP != "" && vpcKey != "" {
					res.Hosts = append(res.Hosts, nodeapi.DiscoveredHost{
						NetworkKey: vpcKey,
						Target:     privIP,
						Method:     "Tencent CVM",
					})
				}
			}
		}

		var cdbOut struct {
			Items []struct {
				InstanceId    string `json:"InstanceId"`
				EngineVersion string `json:"EngineVersion"`
				Vip           string `json:"Vip"`
				Vport         int    `json:"Vport"`
				WanDomain     string `json:"WanDomain"`
				WanPort       int    `json:"WanPort"`
				WanStatus     int    `json:"WanStatus"`
				UniqVpcId     string `json:"UniqVpcId"`
			} `json:"Items"`
		}
		if tc3Post(ctx, hc, "cdb", "2017-03-20", "DescribeDBInstances", region, ak, sk, secToken, map[string]any{"Limit": 100}, &cdbOut) == nil {
			for _, db := range cdbOut.Items {
				if db.WanStatus == 1 && db.WanDomain != "" && db.WanPort > 0 {
					res.Observations = append(res.Observations, nodeapi.DiscoveredEndpoint{
						NetworkKey: "public",
						Hostname:   db.WanDomain,
						Port:       db.WanPort,
						Protocol:   "mysql",
					})
				} else if db.Vip != "" && db.Vport > 0 && db.UniqVpcId != "" {
					res.Observations = append(res.Observations, nodeapi.DiscoveredEndpoint{
						NetworkKey: fmt.Sprintf("vpc:tencent-cloud:%s:%s:%s", caller.AccountId, region, db.UniqVpcId),
						IP:         db.Vip,
						Port:       db.Vport,
						Protocol:   "mysql",
					})
				}
			}
		}
	}
	if len(res.Networks) == 0 && len(res.Hosts) == 0 && firstErr != nil {
		netRep.Status = classifyCloudErr(firstErr)
		netRep.Error = firstErr.Error()
	} else {
		netRep.Status = "ok"
		netRep.Summary = fmt.Sprintf("vpcs=%d, hosts=%d, cdb=%d", len(res.Networks), len(res.Hosts), len(res.Observations))
	}
	netRep.DurationMs = time.Since(netBegan).Milliseconds()
	res.Collectors = append(res.Collectors, netRep)

	dnsBegan := time.Now()
	dnsRep := nodeapi.CollectorReport{Name: "dnspod"}
	var dnsOut struct {
		DomainList []struct {
			Name string `json:"Name"`
		} `json:"DomainList"`
	}
	if derr := tc3Post(ctx, hc, "dnspod", "2021-03-23", "DescribeDomainList", "", ak, sk, secToken, map[string]any{}, &dnsOut); derr != nil {
		dnsRep.Status = classifyCloudErr(derr)
		dnsRep.Error = derr.Error()
	} else {
		for _, d := range dnsOut.DomainList {
			if d.Name != "" {
				res.Hosts = append(res.Hosts, nodeapi.DiscoveredHost{
					NetworkKey: "public",
					Target:     d.Name,
					Method:     "Tencent DNSPod",
				})
			}
		}
		dnsRep.Status = "ok"
		dnsRep.Summary = fmt.Sprintf("domains=%d", len(dnsOut.DomainList))
	}
	dnsRep.DurationMs = time.Since(dnsBegan).Milliseconds()
	res.Collectors = append(res.Collectors, dnsRep)

	cosBegan := time.Now()
	cosRep := nodeapi.CollectorReport{Name: "cos_buckets"}
	buckets, cerr := listTencentCOSBuckets(ctx, hc, ak, sk, secToken, ps)
	if cerr != nil {
		cosRep.Status = classifyCloudErr(cerr)
		cosRep.Error = cerr.Error()
	} else {
		res.Buckets = append(res.Buckets, buckets...)
		cosRep.Status = "ok"
		cosRep.Summary = fmt.Sprintf("buckets=%d", len(buckets))
	}
	cosRep.DurationMs = time.Since(cosBegan).Milliseconds()
	res.Collectors = append(res.Collectors, cosRep)

	res.Summary = fmt.Sprintf("Tencent Cloud %s: %d VPCs, %d hosts, %d buckets", caller.AccountId, len(res.Networks), len(res.Hosts), len(res.Buckets))
	return res, nil
}

func cosGetXML(ctx context.Context, hc *http.Client, host, urlPath, queryStr, ak, sk, secToken string) ([]byte, int, error) {
	cctx, cancel := context.WithTimeout(ctx, cloudCallTimeout)
	defer cancel()
	rawURL := "https://" + host + urlPath
	if queryStr != "" {
		rawURL += "?" + queryStr
	}
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Host", host)
	if secToken != "" {
		req.Header.Set("x-cos-security-token", secToken)
	}
	now := time.Now().Unix()
	keyTime := fmt.Sprintf("%d;%d", now-60, now+600)
	signKeyMac := hmac.New(sha1.New, []byte(sk))
	signKeyMac.Write([]byte(keyTime))
	signKey := hex.EncodeToString(signKeyMac.Sum(nil))

	var paramList, urlParams string
	if queryStr == "acl" {
		paramList = "acl"
		urlParams = "acl="
	} else if queryStr == "max-keys=500" {
		paramList = "max-keys"
		urlParams = "max-keys=500"
	}
	httpString := fmt.Sprintf("get\n%s\n%s\nhost=%s\n", urlPath, urlParams, strings.ToLower(host))
	httpHash := sha1.Sum([]byte(httpString))
	stringToSign := fmt.Sprintf("sha1\n%s\n%s\n", keyTime, hex.EncodeToString(httpHash[:]))
	sigMac := hmac.New(sha1.New, []byte(signKey))
	sigMac.Write([]byte(stringToSign))
	signature := hex.EncodeToString(sigMac.Sum(nil))

	auth := fmt.Sprintf("q-sign-algorithm=sha1&q-ak=%s&q-sign-time=%s&q-key-time=%s&q-header-list=host&q-url-param-list=%s&q-signature=%s",
		ak, keyTime, keyTime, paramList, signature)
	req.Header.Set("Authorization", auth)

	resp, err := hc.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return raw, resp.StatusCode, err
}

func listTencentCOSBuckets(ctx context.Context, hc *http.Client, ak, sk, secToken string, ps *rule.ProbeSet) ([]nodeapi.BucketExposure, error) {
	raw, status, err := cosGetXML(ctx, hc, "service.cos.myqcloud.com", "/", "", ak, sk, secToken)
	if err != nil {
		return nil, err
	}
	if status/100 != 2 {
		return nil, fmt.Errorf("COS HTTP %d", status)
	}
	var parsed struct {
		Buckets []struct {
			Name     string `xml:"Name"`
			Location string `xml:"Location"`
		} `xml:"Buckets>Bucket"`
	}
	if err := xml.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	var out []nodeapi.BucketExposure
	for i, b := range parsed.Buckets {
		if i >= 50 || ctx.Err() != nil || b.Name == "" || b.Location == "" {
			break
		}
		host := fmt.Sprintf("%s.cos.%s.myqcloud.com", b.Name, b.Location)
		exp := nodeapi.BucketExposure{
			Bucket:   b.Name,
			Region:   b.Location,
			Endpoint: "https://" + host,
			Exposure: "private-readable-by-key",
		}
		if aclRaw, aclStatus, aerr := cosGetXML(ctx, hc, host, "/", "acl", ak, sk, secToken); aerr == nil && aclStatus == 200 {
			aclStr := string(aclRaw)
			if strings.Contains(aclStr, "/global/AllUsers") {
				if strings.Contains(aclStr, "<Permission>WRITE</Permission>") || strings.Contains(aclStr, "<Permission>FULL_CONTROL</Permission>") {
					exp.Exposure = "public-write"
				} else {
					exp.Exposure = "public-read-list"
				}
			}
		}
		if listRaw, listStatus, lerr := cosGetXML(ctx, hc, host, "/", "max-keys=500", ak, sk, secToken); lerr == nil && listStatus == 200 {
			var listDoc struct {
				Contents []struct {
					Key          string `xml:"Key"`
					Size         int64  `xml:"Size"`
					LastModified string `xml:"LastModified"`
				} `xml:"Contents"`
			}
			if xml.Unmarshal(listRaw, &listDoc) == nil {
				exp.SampledKeys = len(listDoc.Contents)
				if ps != nil {
					for _, obj := range listDoc.Contents {
						if hit, ok := ps.MatchBucketObject(b.Name, obj.Key, obj.Size, obj.LastModified); ok {
							exp.SensitiveHits = append(exp.SensitiveHits, hit)
						}
					}
				}
			}
		}
		out = append(out, exp)
	}
	return out, nil
}
