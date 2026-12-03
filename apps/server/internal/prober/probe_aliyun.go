package prober

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/rule"
)

type aliyunAPIError struct {
	Status  int
	Code    string `json:"Code"`
	Message string `json:"Message"`
}

func (e *aliyunAPIError) Error() string {
	return fmt.Sprintf("aliyun %s (%d): %s", e.Code, e.Status, e.Message)
}

func isAliyunAuthError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "invalidaccesskeyid") ||
		strings.Contains(msg, "signaturedoesnotmatch") ||
		strings.Contains(msg, "invalidsecuritytoken")
}

func aliyunPercentEncode(s string) string {
	r := url.QueryEscape(s)
	r = strings.ReplaceAll(r, "+", "%20")
	r = strings.ReplaceAll(r, "*", "%2A")
	r = strings.ReplaceAll(r, "%7E", "~")
	return r
}

func aliyunRPC(ctx context.Context, hc *http.Client, endpoint, version, action, ak, sk, secToken string, extra map[string]string, out any) error {
	var nonceBuf [8]byte
	_, _ = rand.Read(nonceBuf[:])
	params := map[string]string{
		"Format":           "JSON",
		"Version":          version,
		"AccessKeyId":      ak,
		"SignatureMethod":  "HMAC-SHA1",
		"Timestamp":        time.Now().UTC().Format("2006-01-02T15:04:05Z"),
		"SignatureVersion": "1.0",
		"SignatureNonce":   hex.EncodeToString(nonceBuf[:]),
		"Action":           action,
	}
	if secToken != "" {
		params["SecurityToken"] = secToken
	}
	for k, v := range extra {
		if v != "" {
			params[k] = v
		}
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var canonical []string
	q := url.Values{}
	for _, k := range keys {
		canonical = append(canonical, aliyunPercentEncode(k)+"="+aliyunPercentEncode(params[k]))
		q.Set(k, params[k])
	}
	stringToSign := "GET&%2F&" + aliyunPercentEncode(strings.Join(canonical, "&"))
	mac := hmac.New(sha1.New, []byte(sk+"&"))
	mac.Write([]byte(stringToSign))
	q.Set("Signature", base64.StdEncoding.EncodeToString(mac.Sum(nil)))

	cctx, cancel := context.WithTimeout(ctx, cloudCallTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, strings.TrimRight(endpoint, "/")+"/?"+q.Encode(), nil)
	if err != nil {
		return err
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
		aerr := &aliyunAPIError{Status: resp.StatusCode}
		_ = json.Unmarshal(raw, aerr)
		if aerr.Code == "" {
			aerr.Message = strings.TrimSpace(string(raw[:min(len(raw), 200)]))
		}
		return aerr
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func probeAlibabaCloud(ctx context.Context, chain *dialer.Chain, task nodeapi.ProbeTask, ps *rule.ProbeSet) (nodeapi.ProbeResult, error) {
	resource := task.Resource
	ak := strings.TrimSpace(resource.Username)
	sk := strings.TrimSpace(resource.Password)
	secToken := extraStr(resource.Extra, "session_token")
	if ak == "" || sk == "" {
		return nodeapi.ProbeResult{Valid: false, InvalidError: "missing Alibaba Cloud access key or secret"}, nil
	}
	defaultRegion := firstNonEmpty(extraStr(resource.Extra, "region"), "cn-hangzhou")
	hc := newChainHTTPClient(chain, cloudCallTimeout, false)

	began := time.Now()
	var caller struct {
		AccountId    string `json:"AccountId"`
		Arn          string `json:"Arn"`
		IdentityType string `json:"IdentityType"`
		PrincipalId  string `json:"PrincipalId"`
	}
	if err := aliyunRPC(ctx, hc, "https://sts.aliyuncs.com", "2015-04-01", "GetCallerIdentity", ak, sk, secToken, nil, &caller); err != nil {
		if isAliyunAuthError(err) {
			return nodeapi.ProbeResult{Valid: false, InvalidError: err.Error()}, nil
		}
		return nodeapi.ProbeResult{}, err
	}

	res := nodeapi.ProbeResult{
		Valid: true,
		Identity: map[string]any{
			"provider":      "alibaba-cloud",
			"account_id":    caller.AccountId,
			"arn":           caller.Arn,
			"identity_type": caller.IdentityType,
			"principal_id":  caller.PrincipalId,
			"region":        defaultRegion,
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
		Regions struct {
			Region []struct {
				RegionId string `json:"RegionId"`
			} `json:"Region"`
		} `json:"Regions"`
	}
	if aliyunRPC(ctx, hc, "https://ecs.aliyuncs.com", "2014-05-26", "DescribeRegions", ak, sk, secToken, nil, &regOut) == nil {
		seen := map[string]bool{defaultRegion: true}
		for _, r := range regOut.Regions.Region {
			if r.RegionId != "" && !seen[r.RegionId] && len(regions) < 6 {
				seen[r.RegionId] = true
				regions = append(regions, r.RegionId)
			}
		}
	}

	var firstErr error
	for _, region := range regions {
		if ctx.Err() != nil {
			break
		}
		var vpcOut struct {
			Vpcs struct {
				Vpc []struct {
					VpcId     string `json:"VpcId"`
					VpcName   string `json:"VpcName"`
					CidrBlock string `json:"CidrBlock"`
				} `json:"Vpc"`
			} `json:"Vpcs"`
		}
		if err := aliyunRPC(ctx, hc, "https://vpc.aliyuncs.com", "2016-04-28", "DescribeVpcs", ak, sk, secToken, map[string]string{"RegionId": region, "PageSize": "50"}, &vpcOut); err != nil {
			if firstErr == nil {
				firstErr = err
			}
		} else {
			for _, v := range vpcOut.Vpcs.Vpc {
				if v.VpcId != "" {
					res.Networks = append(res.Networks, nodeapi.DiscoveredNetwork{
						Key:  fmt.Sprintf("vpc:alibaba-cloud:%s:%s:%s", caller.AccountId, region, v.VpcId),
						Name: firstNonEmpty(v.VpcName, v.VpcId),
						CIDR: v.CidrBlock,
					})
				}
			}
		}

		var ecsOut struct {
			Instances struct {
				Instance []struct {
					PublicIpAddress struct {
						IpAddress []string `json:"IpAddress"`
					} `json:"PublicIpAddress"`
					EipAddress struct {
						IpAddress string `json:"IpAddress"`
					} `json:"EipAddress"`
					VpcAttributes struct {
						VpcId            string `json:"VpcId"`
						PrivateIpAddress struct {
							IpAddress []string `json:"IpAddress"`
						} `json:"PrivateIpAddress"`
					} `json:"VpcAttributes"`
				} `json:"Instance"`
			} `json:"Instances"`
		}
		if aliyunRPC(ctx, hc, "https://ecs.aliyuncs.com", "2014-05-26", "DescribeInstances", ak, sk, secToken, map[string]string{"RegionId": region, "PageSize": "100"}, &ecsOut) == nil {
			for _, inst := range ecsOut.Instances.Instance {
				vpcKey := ""
				if inst.VpcAttributes.VpcId != "" {
					vpcKey = fmt.Sprintf("vpc:alibaba-cloud:%s:%s:%s", caller.AccountId, region, inst.VpcAttributes.VpcId)
				}
				var privIP, pubIP string
				if len(inst.VpcAttributes.PrivateIpAddress.IpAddress) > 0 {
					privIP = inst.VpcAttributes.PrivateIpAddress.IpAddress[0]
				}
				if inst.EipAddress.IpAddress != "" {
					pubIP = inst.EipAddress.IpAddress
				} else if len(inst.PublicIpAddress.IpAddress) > 0 {
					pubIP = inst.PublicIpAddress.IpAddress[0]
				}
				if pubIP != "" {
					res.Hosts = append(res.Hosts, nodeapi.DiscoveredHost{
						NetworkKey: "public",
						Target:     pubIP,
						Method:     "Alibaba ECS",
						BridgeVPC:  vpcKey,
						BridgeIP:   privIP,
					})
				} else if privIP != "" && vpcKey != "" {
					res.Hosts = append(res.Hosts, nodeapi.DiscoveredHost{
						NetworkKey: vpcKey,
						Target:     privIP,
						Method:     "Alibaba ECS",
					})
				}
			}
		}

		var rdsOut struct {
			Items struct {
				DBInstance []struct {
					DBInstanceId        string `json:"DBInstanceId"`
					Engine              string `json:"Engine"`
					EngineVersion       string `json:"EngineVersion"`
					ConnectionString    string `json:"ConnectionString"`
					VpcId               string `json:"VpcId"`
					InstanceNetworkType string `json:"InstanceNetworkType"`
					DBInstanceNetType   string `json:"DBInstanceNetType"`
				} `json:"DBInstance"`
			} `json:"Items"`
		}
		if aliyunRPC(ctx, hc, "https://rds.aliyuncs.com", "2014-08-15", "DescribeDBInstances", ak, sk, secToken, map[string]string{"RegionId": region, "PageSize": "100"}, &rdsOut) == nil {
			for _, db := range rdsOut.Items.DBInstance {
				if db.ConnectionString == "" {
					continue
				}
				netKey := "public"
				if strings.EqualFold(db.DBInstanceNetType, "Intranet") && db.VpcId != "" {
					netKey = fmt.Sprintf("vpc:alibaba-cloud:%s:%s:%s", caller.AccountId, region, db.VpcId)
				}
				port := defaultDBPort(db.Engine)
				res.Observations = append(res.Observations, nodeapi.DiscoveredEndpoint{
					NetworkKey: netKey,
					Hostname:   db.ConnectionString,
					Port:       port,
					Protocol:   strings.ToLower(db.Engine),
				})
			}
		}
	}
	if len(res.Networks) == 0 && len(res.Hosts) == 0 && firstErr != nil {
		netRep.Status = classifyCloudErr(firstErr)
		netRep.Error = firstErr.Error()
	} else {
		netRep.Status = "ok"
		netRep.Summary = fmt.Sprintf("vpcs=%d, hosts=%d, rds=%d", len(res.Networks), len(res.Hosts), len(res.Observations))
	}
	netRep.DurationMs = time.Since(netBegan).Milliseconds()
	res.Collectors = append(res.Collectors, netRep)

	dnsBegan := time.Now()
	dnsRep := nodeapi.CollectorReport{Name: "alidns"}
	var dnsOut struct {
		Domains struct {
			Domain []struct {
				DomainName string `json:"DomainName"`
			} `json:"Domain"`
		} `json:"Domains"`
	}
	if derr := aliyunRPC(ctx, hc, "https://alidns.aliyuncs.com", "2015-01-09", "DescribeDomains", ak, sk, secToken, map[string]string{"PageSize": "100"}, &dnsOut); derr != nil {
		dnsRep.Status = classifyCloudErr(derr)
		dnsRep.Error = derr.Error()
	} else {
		for _, d := range dnsOut.Domains.Domain {
			if d.DomainName != "" {
				res.Hosts = append(res.Hosts, nodeapi.DiscoveredHost{
					NetworkKey: "public",
					Target:     d.DomainName,
					Method:     "Alibaba DNS",
				})
			}
		}
		dnsRep.Status = "ok"
		dnsRep.Summary = fmt.Sprintf("domains=%d", len(dnsOut.Domains.Domain))
	}
	dnsRep.DurationMs = time.Since(dnsBegan).Milliseconds()
	res.Collectors = append(res.Collectors, dnsRep)

	ossBegan := time.Now()
	ossRep := nodeapi.CollectorReport{Name: "oss_buckets"}
	buckets, oerr := listAliyunOSSBuckets(ctx, hc, defaultRegion, ak, sk, secToken, ps)
	if oerr != nil {
		ossRep.Status = classifyCloudErr(oerr)
		ossRep.Error = oerr.Error()
	} else {
		res.Buckets = append(res.Buckets, buckets...)
		ossRep.Status = "ok"
		ossRep.Summary = fmt.Sprintf("buckets=%d", len(buckets))
	}
	ossRep.DurationMs = time.Since(ossBegan).Milliseconds()
	res.Collectors = append(res.Collectors, ossRep)

	res.Summary = fmt.Sprintf("Alibaba Cloud %s: %d VPCs, %d hosts, %d buckets", caller.AccountId, len(res.Networks), len(res.Hosts), len(res.Buckets))
	return res, nil
}

func defaultDBPort(engine string) int {
	switch strings.ToLower(engine) {
	case "postgresql", "postgres":
		return 5432
	case "redis":
		return 6379
	case "mongodb":
		return 27017
	case "mssql", "sqlserver":
		return 1433
	default:
		return 3306
	}
}

func ossRequest(ctx context.Context, hc *http.Client, rawURL, canonicalResource, ak, sk, secToken string) ([]byte, int, error) {
	cctx, cancel := context.WithTimeout(ctx, cloudCallTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, err
	}
	dateStr := time.Now().UTC().Format(http.TimeFormat)
	req.Header.Set("Date", dateStr)
	var canonHeaders string
	if secToken != "" {
		req.Header.Set("x-oss-security-token", secToken)
		canonHeaders = "x-oss-security-token:" + secToken + "\n"
	}
	stringToSign := "GET\n\n\n" + dateStr + "\n" + canonHeaders + canonicalResource
	mac := hmac.New(sha1.New, []byte(sk))
	mac.Write([]byte(stringToSign))
	req.Header.Set("Authorization", "OSS "+ak+":"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))

	resp, err := hc.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return raw, resp.StatusCode, err
}

func listAliyunOSSBuckets(ctx context.Context, hc *http.Client, defaultRegion, ak, sk, secToken string, ps *rule.ProbeSet) ([]nodeapi.BucketExposure, error) {
	serviceURL := fmt.Sprintf("https://oss-%s.aliyuncs.com/", defaultRegion)
	raw, status, err := ossRequest(ctx, hc, serviceURL, "/", ak, sk, secToken)
	if err != nil {
		return nil, err
	}
	if status/100 != 2 {
		return nil, fmt.Errorf("OSS HTTP %d: %s", status, strings.TrimSpace(string(raw[:min(len(raw), 200)])))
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
		if i >= 50 || ctx.Err() != nil || b.Name == "" {
			break
		}
		loc := firstNonEmpty(b.Location, "oss-"+defaultRegion)
		endpoint := fmt.Sprintf("https://%s.%s.aliyuncs.com", b.Name, loc)
		exp := nodeapi.BucketExposure{
			Bucket:   b.Name,
			Region:   strings.TrimPrefix(loc, "oss-"),
			Endpoint: endpoint,
			Exposure: "private-readable-by-key",
		}
		if aclRaw, aclStatus, aerr := ossRequest(ctx, hc, endpoint+"/?acl", "/"+b.Name+"/?acl", ak, sk, secToken); aerr == nil && aclStatus == 200 {
			var aclDoc struct {
				Grant string `xml:"AccessControlList>Grant"`
			}
			if xml.Unmarshal(aclRaw, &aclDoc) == nil {
				switch aclDoc.Grant {
				case "public-read-write":
					exp.Exposure = "public-write"
				case "public-read":
					exp.Exposure = "public-read-list"
				}
			}
		}
		if listRaw, listStatus, lerr := ossRequest(ctx, hc, endpoint+"/?max-keys=500", "/"+b.Name+"/", ak, sk, secToken); lerr == nil && listStatus == 200 {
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
