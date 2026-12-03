package prober

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"

	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/rule"
)

const (
	cloudCallTimeout   = 20 * time.Second
	bucketSampleLimit  = 500
	emptyPayloadSHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

func newChainHTTPClient(chain *dialer.Chain, timeout time.Duration, insecureTLS bool) *http.Client {
	tr := &http.Transport{
		DialContext:           chain.DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: timeout,
		MaxIdleConnsPerHost:   8,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: insecureTLS}, //nolint:gosec // custom S3-compatible internal endpoints may use self-signed certificates
	}
	return &http.Client{Transport: tr, Timeout: timeout}
}

func isAWSAuthFailure(err error) bool {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.ErrorCode() {
		case "InvalidClientTokenId", "SignatureDoesNotMatch", "ExpiredToken", "ExpiredTokenException", "UnrecognizedClientException", "InvalidAccessKeyId":
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "invalidclienttokenid") ||
		strings.Contains(msg, "signaturedoesnotmatch") ||
		strings.Contains(msg, "invalidaccesskeyid") ||
		strings.Contains(msg, "expiredtoken")
}

func classifyCloudErr(err error) string {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		code := strings.ToLower(apiErr.ErrorCode())
		if strings.Contains(code, "denied") || strings.Contains(code, "unauthorized") || strings.Contains(code, "forbidden") {
			return "denied"
		}
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "accessdenied") || strings.Contains(msg, "unauthorized") || strings.Contains(msg, "403") || strings.Contains(msg, "forbidden") {
		return "denied"
	}
	return "failed"
}

func probeAWS(ctx context.Context, chain *dialer.Chain, task nodeapi.ProbeTask, ps *rule.ProbeSet) (nodeapi.ProbeResult, error) {
	resource := task.Resource
	ak := strings.TrimSpace(resource.Username)
	sk := strings.TrimSpace(resource.Password)
	sessionToken := extraStr(resource.Extra, "session_token")
	if ak == "" || sk == "" {
		return nodeapi.ProbeResult{Valid: false, InvalidError: "missing AWS access key or secret key"}, nil
	}
	defaultRegion := firstNonEmpty(extraStr(resource.Extra, "region"), "us-east-1")
	hc := newChainHTTPClient(chain, cloudCallTimeout, false)
	creds := credentials.NewStaticCredentialsProvider(ak, sk, sessionToken)

	awsCfg := aws.Config{
		Region:      defaultRegion,
		Credentials: creds,
		HTTPClient:  hc,
	}

	began := time.Now()
	stsClient := sts.NewFromConfig(awsCfg)
	idCtx, idCancel := context.WithTimeout(ctx, cloudCallTimeout)
	caller, err := stsClient.GetCallerIdentity(idCtx, &sts.GetCallerIdentityInput{})
	idCancel()
	if err != nil {
		if isAWSAuthFailure(err) {
			return nodeapi.ProbeResult{Valid: false, InvalidError: err.Error()}, nil
		}
		return nodeapi.ProbeResult{}, err
	}

	accountID := aws.ToString(caller.Account)
	arn := aws.ToString(caller.Arn)
	userID := aws.ToString(caller.UserId)
	res := nodeapi.ProbeResult{
		Valid: true,
		Identity: map[string]any{
			"provider":   "aws",
			"account_id": accountID,
			"arn":        arn,
			"user_id":    userID,
			"region":     defaultRegion,
		},
		Collectors: []nodeapi.CollectorReport{{
			Name:       "sts_identity",
			Status:     "ok",
			DurationMs: time.Since(began).Milliseconds(),
			Summary:    fmt.Sprintf("account=%s, arn=%s", accountID, arn),
		}},
	}

	regions := listAWSRegions(ctx, hc, creds, defaultRegion)

	vpcStarted := time.Now()
	vpcRep := nodeapi.CollectorReport{Name: "compute_network"}
	vpcCount, instCount, rdsCount := 0, 0, 0
	var firstVPCWErr error
	for _, region := range regions {
		if ctx.Err() != nil {
			break
		}
		vpcs, verr := queryAWSVPCs(ctx, hc, creds, region, accountID)
		if verr != nil {
			if firstVPCWErr == nil {
				firstVPCWErr = verr
			}
		} else {
			vpcCount += len(vpcs)
			res.Networks = append(res.Networks, vpcs...)
		}

		hosts, eps, ierr := queryAWSEC2(ctx, hc, creds, region, accountID)
		if ierr == nil {
			instCount += len(hosts) + len(eps)
			res.Hosts = append(res.Hosts, hosts...)
			res.Observations = append(res.Observations, eps...)
		}

		rdsEps, rdsHosts, rerr := queryAWSRDS(ctx, hc, creds, region, accountID)
		if rerr == nil {
			rdsCount += len(rdsEps)
			res.Observations = append(res.Observations, rdsEps...)
			res.Hosts = append(res.Hosts, rdsHosts...)
		}
	}
	if vpcCount == 0 && instCount == 0 && rdsCount == 0 && firstVPCWErr != nil {
		vpcRep.Status = classifyCloudErr(firstVPCWErr)
		vpcRep.Error = firstVPCWErr.Error()
	} else {
		vpcRep.Status = "ok"
		vpcRep.Summary = fmt.Sprintf("vpcs=%d, ec2=%d, rds=%d", vpcCount, instCount, rdsCount)
	}
	vpcRep.DurationMs = time.Since(vpcStarted).Milliseconds()
	res.Collectors = append(res.Collectors, vpcRep)

	dnsStarted := time.Now()
	dnsRep := nodeapi.CollectorReport{Name: "route53"}
	zones, zerr := queryAWSRoute53Zones(ctx, hc, creds)
	if zerr != nil {
		dnsRep.Status = classifyCloudErr(zerr)
		dnsRep.Error = zerr.Error()
	} else {
		res.Hosts = append(res.Hosts, zones...)
		dnsRep.Status = "ok"
		dnsRep.Summary = fmt.Sprintf("zones=%d", len(zones))
	}
	dnsRep.DurationMs = time.Since(dnsStarted).Milliseconds()
	res.Collectors = append(res.Collectors, dnsRep)

	s3Started := time.Now()
	s3Rep := nodeapi.CollectorReport{Name: "s3_buckets"}
	buckets, berr := inspectS3Buckets(ctx, awsCfg, hc, "", ps, budgetOf(task))
	if berr != nil {
		s3Rep.Status = classifyCloudErr(berr)
		s3Rep.Error = berr.Error()
	} else {
		res.Buckets = append(res.Buckets, buckets...)
		s3Rep.Status = "ok"
		s3Rep.Summary = fmt.Sprintf("buckets=%d", len(buckets))
	}
	s3Rep.DurationMs = time.Since(s3Started).Milliseconds()
	res.Collectors = append(res.Collectors, s3Rep)

	res.Summary = fmt.Sprintf("AWS %s: %d VPCs, %d hosts, %d buckets", accountID, len(res.Networks), len(res.Hosts), len(res.Buckets))
	return res, nil
}

func probeS3(ctx context.Context, chain *dialer.Chain, task nodeapi.ProbeTask, ps *rule.ProbeSet) (nodeapi.ProbeResult, error) {
	resource := task.Resource
	ak := strings.TrimSpace(resource.Username)
	sk := strings.TrimSpace(resource.Password)
	if ak == "" || sk == "" {
		return nodeapi.ProbeResult{Valid: false, InvalidError: "missing S3 access key or secret key"}, nil
	}
	endpoint := strings.TrimSpace(firstNonEmpty(resource.Address, extraStr(resource.Extra, "endpoint")))
	if endpoint != "" && !strings.Contains(endpoint, "://") {
		scheme := "https://"
		if extraBool(resource.Extra, "insecure") {
			scheme = "http://"
		}
		endpoint = scheme + endpoint
	}
	region := firstNonEmpty(extraStr(resource.Extra, "region"), "us-east-1")
	pathStyle := extraBool(resource.Extra, "path_style") || endpoint != ""
	hc := newChainHTTPClient(chain, cloudCallTimeout, extraBool(resource.Extra, "insecure_tls"))

	awsCfg := aws.Config{
		Region:      region,
		Credentials: credentials.NewStaticCredentialsProvider(ak, sk, extraStr(resource.Extra, "session_token")),
		HTTPClient:  hc,
	}
	if endpoint != "" {
		awsCfg.BaseEndpoint = aws.String(endpoint)
	}

	began := time.Now()
	s3Client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		o.UsePathStyle = pathStyle
	})

	targetBucket := strings.TrimSpace(extraStr(resource.Extra, "bucket"))
	var bucketNames []string
	if targetBucket != "" {
		bucketNames = []string{targetBucket}
	} else {
		lctx, cancel := context.WithTimeout(ctx, cloudCallTimeout)
		out, err := s3Client.ListBuckets(lctx, &s3.ListBucketsInput{})
		cancel()
		if err != nil {
			if isAWSAuthFailure(err) {
				return nodeapi.ProbeResult{Valid: false, InvalidError: err.Error()}, nil
			}
			var apiErr smithy.APIError
			if errors.As(err, &apiErr) && (apiErr.ErrorCode() == "InvalidAccessKeyId" || apiErr.ErrorCode() == "SignatureDoesNotMatch") {
				return nodeapi.ProbeResult{Valid: false, InvalidError: err.Error()}, nil
			}
			return nodeapi.ProbeResult{}, err
		}
		for _, b := range out.Buckets {
			if name := aws.ToString(b.Name); name != "" {
				bucketNames = append(bucketNames, name)
			}
		}
	}

	var exposures []nodeapi.BucketExposure
	for _, bname := range bucketNames {
		if ctx.Err() != nil {
			break
		}
		exp := inspectSingleS3Bucket(ctx, s3Client, hc, bname, region, endpoint, ps, budgetOf(task))
		exposures = append(exposures, exp)
	}

	res := nodeapi.ProbeResult{
		Valid: true,
		Identity: map[string]any{
			"provider":    "s3",
			"endpoint":    endpoint,
			"region":      region,
			"access_key":  ak,
			"bucket_only": targetBucket,
		},
		Buckets: exposures,
		Collectors: []nodeapi.CollectorReport{{
			Name:       "s3_inventory",
			Status:     "ok",
			DurationMs: time.Since(began).Milliseconds(),
			Summary:    fmt.Sprintf("buckets=%d", len(exposures)),
		}},
		Summary: fmt.Sprintf("S3 (%s): %d buckets", firstNonEmpty(endpoint, region), len(exposures)),
	}
	return res, nil
}

func inspectS3Buckets(ctx context.Context, baseCfg aws.Config, hc *http.Client, customEndpoint string, ps *rule.ProbeSet, maxKeys int) ([]nodeapi.BucketExposure, error) {
	client := s3.NewFromConfig(baseCfg)
	lctx, cancel := context.WithTimeout(ctx, cloudCallTimeout)
	out, err := client.ListBuckets(lctx, &s3.ListBucketsInput{})
	cancel()
	if err != nil {
		return nil, err
	}
	var res []nodeapi.BucketExposure
	for i, b := range out.Buckets {
		if i >= 50 || ctx.Err() != nil { // ponytail: cap bucket inspection at 50 per resource run
			break
		}
		name := aws.ToString(b.Name)
		if name == "" {
			continue
		}
		region := baseCfg.Region
		locCtx, locCancel := context.WithTimeout(ctx, 8*time.Second)
		if loc, lerr := client.GetBucketLocation(locCtx, &s3.GetBucketLocationInput{Bucket: aws.String(name)}); lerr == nil {
			if r := string(loc.LocationConstraint); r != "" {
				if r == "EU" {
					region = "eu-west-1"
				} else {
					region = r
				}
			} else {
				region = "us-east-1"
			}
		}
		locCancel()

		regCfg := baseCfg
		regCfg.Region = region
		regClient := s3.NewFromConfig(regCfg)
		res = append(res, inspectSingleS3Bucket(ctx, regClient, hc, name, region, customEndpoint, ps, maxKeys))
	}
	return res, nil
}

func inspectSingleS3Bucket(ctx context.Context, client *s3.Client, hc *http.Client, bucket, region, customEndpoint string, ps *rule.ProbeSet, maxKeys int) nodeapi.BucketExposure {
	exp := nodeapi.BucketExposure{
		Bucket:   bucket,
		Region:   region,
		Endpoint: customEndpoint,
		Exposure: "private-readable-by-key",
	}

	pctx, pcancel := context.WithTimeout(ctx, 6*time.Second)
	if pab, err := client.GetPublicAccessBlock(pctx, &s3.GetPublicAccessBlockInput{Bucket: aws.String(bucket)}); err == nil && pab.PublicAccessBlockConfiguration != nil {
		c := pab.PublicAccessBlockConfiguration
		if aws.ToBool(c.BlockPublicAcls) && aws.ToBool(c.BlockPublicPolicy) && aws.ToBool(c.IgnorePublicAcls) && aws.ToBool(c.RestrictPublicBuckets) {
			exp.PublicBlock = "enforced"
		} else {
			exp.PublicBlock = "partial"
		}
	}
	pcancel()

	var policyPublic, aclPublicRead, aclPublicWrite bool
	polCtx, polCancel := context.WithTimeout(ctx, 6*time.Second)
	if psOut, err := client.GetBucketPolicyStatus(polCtx, &s3.GetBucketPolicyStatusInput{Bucket: aws.String(bucket)}); err == nil && psOut.PolicyStatus != nil {
		policyPublic = aws.ToBool(psOut.PolicyStatus.IsPublic)
	}
	polCancel()

	aclCtx, aclCancel := context.WithTimeout(ctx, 6*time.Second)
	if aclOut, err := client.GetBucketAcl(aclCtx, &s3.GetBucketAclInput{Bucket: aws.String(bucket)}); err == nil {
		for _, g := range aclOut.Grants {
			if g.Grantee == nil {
				continue
			}
			uri := aws.ToString(g.Grantee.URI)
			if strings.HasSuffix(uri, "/AllUsers") || strings.HasSuffix(uri, "/AuthenticatedUsers") {
				perm := string(g.Permission)
				switch perm {
				case "WRITE", "WRITE_ACP", "FULL_CONTROL":
					aclPublicWrite = true
				case "READ", "READ_ACP":
					aclPublicRead = true
				}
			}
		}
	}
	aclCancel()

	// 匿名只读复核 (max-keys=1).
	anonURL := buildAnonBucketURL(bucket, region, customEndpoint)
	if anonURL != "" && exp.PublicBlock != "enforced" {
		actx, acancel := context.WithTimeout(ctx, 6*time.Second)
		req, rerr := http.NewRequestWithContext(actx, http.MethodGet, anonURL+"?list-type=2&max-keys=1", nil)
		if rerr == nil {
			if resp, herr := hc.Do(req); herr == nil {
				io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					exp.AnonVerified = true
				}
			}
		}
		acancel()
	}

	switch {
	case aclPublicWrite && exp.PublicBlock != "enforced":
		exp.Exposure = "public-write"
	case exp.AnonVerified || ((policyPublic || aclPublicRead) && exp.PublicBlock != "enforced"):
		exp.Exposure = "public-read-list"
	}

	// 仅列举对象元数据 (零次 GetObject): 按规则前缀翻页至预算上限并记录 KeysTotal/SampledKeys.
	if maxKeys <= 0 {
		maxKeys = defaultMaxKeys
	}
	prefixes := []string{""}
	if ps != nil {
		if pp := ps.BucketPrefixes(); len(pp) > 0 {
			prefixes = pp
		}
	}
	seenKey := map[string]bool{}
	sample := 0
	for _, prefix := range prefixes {
		var contToken *string
		for {
			octx, ocancel := context.WithTimeout(ctx, 10*time.Second)
			pageSize := int32(min(1000, maxKeys-sample))
			in := &s3.ListObjectsV2Input{
				Bucket:  aws.String(bucket),
				MaxKeys: &pageSize,
			}
			if prefix != "" {
				in.Prefix = aws.String(prefix)
			}
			if contToken != nil {
				in.ContinuationToken = contToken
			}
			listOut, lerr := client.ListObjectsV2(octx, in)
			ocancel()
			if lerr != nil {
				if classifyCloudErr(lerr) == "denied" && exp.Exposure == "private-readable-by-key" {
					exp.Exposure = "access-denied"
				}
				return exp
			}
			for _, obj := range listOut.Contents {
				key := aws.ToString(obj.Key)
				if seenKey[key] {
					continue
				}
				seenKey[key] = true
				sample++
				var mod string
				if obj.LastModified != nil {
					mod = obj.LastModified.UTC().Format(time.RFC3339)
				}
				if ps != nil {
					if hit, ok := ps.MatchBucketObject(bucket, key, aws.ToInt64(obj.Size), mod); ok {
						exp.SensitiveHits = append(exp.SensitiveHits, hit)
					}
				}
			}
			if listOut.KeyCount != nil {
				exp.KeysTotal += int(aws.ToInt32(listOut.KeyCount))
			}
			if sample >= maxKeys {
				break
			}
			if listOut.IsTruncated != nil && aws.ToBool(listOut.IsTruncated) && listOut.NextContinuationToken != nil {
				contToken = listOut.NextContinuationToken
				continue
			}
			break
		}
		if sample >= maxKeys {
			break
		}
	}
	exp.SampledKeys = sample
	return exp
}

func buildAnonBucketURL(bucket, region, customEndpoint string) string {
	if customEndpoint != "" {
		return strings.TrimRight(customEndpoint, "/") + "/" + url.PathEscape(bucket)
	}
	if bucket == "" {
		return ""
	}
	if region == "" || region == "us-east-1" {
		return "https://" + bucket + ".s3.amazonaws.com"
	}
	return "https://" + bucket + ".s3." + region + ".amazonaws.com"
}

func awsQueryXML(ctx context.Context, hc *http.Client, creds aws.CredentialsProvider, service, region, endpoint string, params url.Values, out any) error {
	cctx, cancel := context.WithTimeout(ctx, cloudCallTimeout)
	defer cancel()

	var rawURL string
	var bodyReader io.Reader
	method := http.MethodPost
	payloadHash := emptyPayloadSHA256
	if service == "route53" {
		method = http.MethodGet
		rawURL = endpoint
		if len(params) > 0 {
			rawURL += "?" + params.Encode()
		}
	} else {
		encoded := params.Encode()
		sum := sha256.Sum256([]byte(encoded))
		payloadHash = hex.EncodeToString(sum[:])
		bodyReader = strings.NewReader(encoded)
		rawURL = endpoint
	}

	req, err := http.NewRequestWithContext(cctx, method, rawURL, bodyReader)
	if err != nil {
		return err
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	}
	cv, err := creds.Retrieve(cctx)
	if err != nil {
		return err
	}
	signer := v4.NewSigner()
	if err := signer.SignHTTP(cctx, cv, req, payloadHash, service, region, time.Now().UTC()); err != nil {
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
		return fmt.Errorf("%s %s HTTP %d: %s", service, region, resp.StatusCode, strings.TrimSpace(string(raw[:min(len(raw), 240)])))
	}
	if out == nil {
		return nil
	}
	return xml.Unmarshal(raw, out)
}

func listAWSRegions(ctx context.Context, hc *http.Client, creds aws.CredentialsProvider, defaultRegion string) []string {
	var resp struct {
		Regions []struct {
			Name string `xml:"regionName"`
		} `xml:"regionInfo>item"`
	}
	q := url.Values{
		"Action":  {"DescribeRegions"},
		"Version": {"2016-11-15"},
	}
	endpoint := fmt.Sprintf("https://ec2.%s.amazonaws.com/", defaultRegion)
	if err := awsQueryXML(ctx, hc, creds, "ec2", defaultRegion, endpoint, q, &resp); err != nil || len(resp.Regions) == 0 {
		return []string{defaultRegion}
	}
	seen := map[string]bool{defaultRegion: true}
	out := []string{defaultRegion}
	for _, r := range resp.Regions {
		if r.Name != "" && !seen[r.Name] && len(out) < 8 { // ponytail: inspect default + up to 7 active regions
			seen[r.Name] = true
			out = append(out, r.Name)
		}
	}
	return out
}

func queryAWSVPCs(ctx context.Context, hc *http.Client, creds aws.CredentialsProvider, region, accountID string) ([]nodeapi.DiscoveredNetwork, error) {
	var resp struct {
		Items []struct {
			VpcID string `xml:"vpcId"`
			CIDR  string `xml:"cidrBlock"`
			Tags  []struct {
				Key   string `xml:"key"`
				Value string `xml:"value"`
			} `xml:"tagSet>item"`
		} `xml:"vpcSet>item"`
	}
	q := url.Values{"Action": {"DescribeVpcs"}, "Version": {"2016-11-15"}}
	if err := awsQueryXML(ctx, hc, creds, "ec2", region, fmt.Sprintf("https://ec2.%s.amazonaws.com/", region), q, &resp); err != nil {
		return nil, err
	}
	var out []nodeapi.DiscoveredNetwork
	for _, v := range resp.Items {
		if v.VpcID == "" {
			continue
		}
		var name string
		for _, t := range v.Tags {
			if t.Key == "Name" {
				name = t.Value
				break
			}
		}
		out = append(out, nodeapi.DiscoveredNetwork{
			Key:  fmt.Sprintf("vpc:aws:%s:%s:%s", accountID, region, v.VpcID),
			Name: firstNonEmpty(name, v.VpcID),
			CIDR: v.CIDR,
		})
	}
	return out, nil
}

func queryAWSEC2(ctx context.Context, hc *http.Client, creds aws.CredentialsProvider, region, accountID string) ([]nodeapi.DiscoveredHost, []nodeapi.DiscoveredEndpoint, error) {
	var resp struct {
		Reservations []struct {
			Instances []struct {
				InstanceID string `xml:"instanceId"`
				State      string `xml:"instanceState>name"`
				VpcID      string `xml:"vpcId"`
				PrivateIP  string `xml:"privateIpAddress"`
				PublicIP   string `xml:"ipAddress"`
				PublicDNS  string `xml:"dnsName"`
			} `xml:"instancesSet>item"`
		} `xml:"reservationSet>item"`
	}
	q := url.Values{"Action": {"DescribeInstances"}, "Version": {"2016-11-15"}}
	if err := awsQueryXML(ctx, hc, creds, "ec2", region, fmt.Sprintf("https://ec2.%s.amazonaws.com/", region), q, &resp); err != nil {
		return nil, nil, err
	}
	var hosts []nodeapi.DiscoveredHost
	var eps []nodeapi.DiscoveredEndpoint
	for _, r := range resp.Reservations {
		for _, inst := range r.Instances {
			if inst.State != "" && inst.State != "running" {
				continue
			}
			vpcKey := ""
			if inst.VpcID != "" {
				vpcKey = fmt.Sprintf("vpc:aws:%s:%s:%s", accountID, region, inst.VpcID)
			}
			if inst.PublicIP != "" {
				hosts = append(hosts, nodeapi.DiscoveredHost{
					NetworkKey: "public",
					Target:     inst.PublicIP,
					Method:     "AWS EC2",
					BridgeVPC:  vpcKey,
					BridgeIP:   inst.PrivateIP,
				})
			} else if inst.PrivateIP != "" && vpcKey != "" {
				hosts = append(hosts, nodeapi.DiscoveredHost{
					NetworkKey: vpcKey,
					Target:     inst.PrivateIP,
					Method:     "AWS EC2",
				})
			}
			if inst.PublicDNS != "" {
				hosts = append(hosts, nodeapi.DiscoveredHost{
					NetworkKey: "public",
					Target:     inst.PublicDNS,
					Method:     "AWS EC2",
				})
			}
		}
	}
	return hosts, eps, nil
}

func queryAWSRDS(ctx context.Context, hc *http.Client, creds aws.CredentialsProvider, region, accountID string) ([]nodeapi.DiscoveredEndpoint, []nodeapi.DiscoveredHost, error) {
	var resp struct {
		Instances []struct {
			ID        string `xml:"DBInstanceIdentifier"`
			Engine    string `xml:"Engine"`
			EngineVer string `xml:"EngineVersion"`
			Publicly  bool   `xml:"PubliclyAccessible"`
			Address   string `xml:"Endpoint>Address"`
			Port      int    `xml:"Endpoint>Port"`
			VpcID     string `xml:"DBSubnetGroup>VpcId"`
		} `xml:"DescribeDBInstancesResult>DBInstances>DBInstance"`
	}
	q := url.Values{"Action": {"DescribeDBInstances"}, "Version": {"2014-10-31"}}
	if err := awsQueryXML(ctx, hc, creds, "rds", region, fmt.Sprintf("https://rds.%s.amazonaws.com/", region), q, &resp); err != nil {
		return nil, nil, err
	}
	var eps []nodeapi.DiscoveredEndpoint
	var hosts []nodeapi.DiscoveredHost
	for _, db := range resp.Instances {
		if db.Address == "" || db.Port <= 0 {
			continue
		}
		netKey := "public"
		if !db.Publicly && db.VpcID != "" {
			netKey = fmt.Sprintf("vpc:aws:%s:%s:%s", accountID, region, db.VpcID)
		}
		eps = append(eps, nodeapi.DiscoveredEndpoint{
			NetworkKey: netKey,
			Hostname:   db.Address,
			Port:       db.Port,
			Protocol:   strings.ToLower(db.Engine),
		})
	}
	return eps, hosts, nil
}

func queryAWSRoute53Zones(ctx context.Context, hc *http.Client, creds aws.CredentialsProvider) ([]nodeapi.DiscoveredHost, error) {
	var resp struct {
		Zones []struct {
			Name    string `xml:"Name"`
			Private bool   `xml:"Config>PrivateZone"`
		} `xml:"HostedZones>HostedZone"`
	}
	if err := awsQueryXML(ctx, hc, creds, "route53", "us-east-1", "https://route53.amazonaws.com/2013-04-01/hostedzone", nil, &resp); err != nil {
		return nil, err
	}
	var hosts []nodeapi.DiscoveredHost
	for _, z := range resp.Zones {
		if z.Private {
			continue
		}
		domain := strings.TrimSuffix(strings.TrimSpace(z.Name), ".")
		if domain != "" {
			hosts = append(hosts, nodeapi.DiscoveredHost{
				NetworkKey: "public",
				Target:     domain,
				Method:     "AWS Route53",
			})
		}
	}
	return hosts, nil
}

func probeOpenAI(ctx context.Context, chain *dialer.Chain, task nodeapi.ProbeTask, _ *rule.ProbeSet) (nodeapi.ProbeResult, error) {
	return probeModelCatalogAPI(ctx, chain, task, "openai", "https://api.openai.com", "/v1/models", func(req *http.Request, secret string, extra map[string]any) {
		req.Header.Set("Authorization", "Bearer "+secret)
		if org := extraStr(extra, "organization"); org != "" {
			req.Header.Set("OpenAI-Organization", org)
		}
	})
}

func probeAnthropic(ctx context.Context, chain *dialer.Chain, task nodeapi.ProbeTask, _ *rule.ProbeSet) (nodeapi.ProbeResult, error) {
	return probeModelCatalogAPI(ctx, chain, task, "anthropic", "https://api.anthropic.com", "/v1/models", func(req *http.Request, secret string, _ map[string]any) {
		req.Header.Set("x-api-key", secret)
		req.Header.Set("anthropic-version", "2023-06-01")
	})
}

func probeModelCatalogAPI(
	ctx context.Context,
	chain *dialer.Chain,
	task nodeapi.ProbeTask,
	provider, defaultBase, modelsPath string,
	setAuth func(req *http.Request, secret string, extra map[string]any),
) (nodeapi.ProbeResult, error) {
	resource := task.Resource
	secret := strings.TrimSpace(resource.Password)
	if secret == "" {
		return nodeapi.ProbeResult{Valid: false, InvalidError: "empty API key"}, nil
	}
	baseURL := strings.TrimRight(firstNonEmpty(resource.Address, extraStr(resource.Extra, "base_url"), defaultBase), "/")
	if !strings.Contains(baseURL, "://") {
		baseURL = "https://" + baseURL
	}
	endpointURL := baseURL + modelsPath
	if strings.HasSuffix(baseURL, "/v1") && strings.HasPrefix(modelsPath, "/v1/") {
		endpointURL = baseURL + strings.TrimPrefix(modelsPath, "/v1")
	}

	hc := newChainHTTPClient(chain, cloudCallTimeout, extraBool(resource.Extra, "insecure_tls"))
	began := time.Now()
	rctx, cancel := context.WithTimeout(ctx, cloudCallTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(rctx, http.MethodGet, endpointURL, nil)
	if err != nil {
		return nodeapi.ProbeResult{}, err
	}
	setAuth(req, secret, resource.Extra)

	resp, err := hc.Do(req)
	if err != nil {
		return nodeapi.ProbeResult{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nodeapi.ProbeResult{}, err
	}

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nodeapi.ProbeResult{
			Valid:        false,
			InvalidError: fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw[:min(len(raw), 200)]))),
		}, nil
	}
	if resp.StatusCode/100 != 2 {
		return nodeapi.ProbeResult{}, fmt.Errorf("%s models endpoint returned HTTP %d", provider, resp.StatusCode)
	}

	var catalog struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(raw, &catalog)
	var models []string
	for i, m := range catalog.Data {
		if m.ID != "" && i < 25 {
			models = append(models, m.ID)
		}
	}

	identity := map[string]any{
		"provider":    provider,
		"base_url":    baseURL,
		"model_count": len(catalog.Data),
		"models":      models,
	}
	if org := resp.Header.Get("openai-organization"); org != "" {
		identity["organization"] = org
	}
	if rl := resp.Header.Get("x-ratelimit-limit-requests"); rl != "" {
		identity["ratelimit_requests"] = rl
	}
	if rl := resp.Header.Get("anthropic-ratelimit-requests-limit"); rl != "" {
		identity["ratelimit_requests"] = rl
	}

	return nodeapi.ProbeResult{
		Valid:    true,
		Identity: identity,
		Collectors: []nodeapi.CollectorReport{{
			Name:       "models_catalog",
			Status:     "ok",
			DurationMs: time.Since(began).Milliseconds(),
			Summary:    fmt.Sprintf("models=%d", len(catalog.Data)),
		}},
		Summary: fmt.Sprintf("%s (%s): %d accessible models", provider, baseURL, len(catalog.Data)),
	}, nil
}
