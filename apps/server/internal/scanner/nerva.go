package scanner

import (
	"context"
	"crypto/tls"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/praetorian-inc/nerva/pkg/plugins"

	// 仅引入 Nerva TCP/TLS 插件; 排除 http/fingerprinters (避免 GPL-3.0 wappalyzergo), ssh (避免主动口令登录) 及 UDP/SCTP 插件.
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/activemq"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/ajp"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/amqp"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/anydesk"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/atg"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/bgp"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/cassandra"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/citrixica"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/clickhouse"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/crimsonv3"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/cups"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/db2"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/diameter"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/dns"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/docker"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/echo"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/ethernetip"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/firebird"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/fox"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/ftp"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/gesrtp"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/git"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/glassfish"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/grpc"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/h323"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/hartip"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/iec104"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/imap"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/influxdb"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/ipp"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/irc"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/javarmi"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/jdwp"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/jetdirect"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/kafka/kafkaNew"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/kafka/kafkaOld"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/kerberos"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/ldap"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/librechat"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/linuxrpc"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/managesieve"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/melsecq"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/memcached"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/mikrotikwinbox"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/milvus"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/modbus"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/mongodb"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/mqtt/mqtt3"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/mqtt/mqtt5"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/msrpc"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/mssql"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/mysql"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/mysqlx"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/nats"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/neo4j"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/nfs"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/nrpe"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/omronfins"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/opcua"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/openvpn"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/oracleagile"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/oracledb"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/oracledirectory"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/oracleebs"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/oracleformsreports"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/oraclegoldengate"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/oraclehttp"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/oraclehyperion"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/oracleidentity"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/oracleinfra"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/oraclejdesiebel"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/oraclemft"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/oracleobiee"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/oracleords"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/oracleouaf"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/oracleprotocoldb"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/oraclesbc"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/oraclespatialstudio"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/pcworx"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/peoplesoft"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/pop3"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/postgresql"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/pptp"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/proconos"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/profinet"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/pulsar"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/qdrant"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/rdp"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/redis"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/redissentinel"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/rsync"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/rtmp"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/rtsp"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/s7comm"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/sccp"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/sip"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/smartinstall"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/smb"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/smpp"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/smtp"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/snpp"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/socks4"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/socks5"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/sonarqube"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/svn"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/sybase"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/teamviewer"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/telnet"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/unitronics"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/vmware"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/vnc"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/webcenter"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/weblogic"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/x11"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/xmpp"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/zabbix"
	_ "github.com/praetorian-inc/nerva/pkg/plugins/services/zookeeper"
)

const (
	pluginTimeout = 2 * time.Second
	maxPlugins    = 4
)

var pluginAliases = map[string]string{"postgresql": "postgres"}

// identify 按 Banner 协议名与端口优先级试探 Nerva 插件 (至多 maxPlugins 个), 首个命中写入 o.Protocol.
func identify(ctx context.Context, o *Observation, dial dialFunc) {
	overTLS := o.Security == "tls"
	kind := plugins.TCP
	if overTLS {
		kind = plugins.TCPTLS
	}
	name := strings.ToLower(o.Protocol)
	if alias, ok := pluginAliases[name]; ok {
		name = alias
	}
	var named, byPort []plugins.Plugin
	for _, p := range plugins.Plugins[kind] {
		switch {
		case name != "" && strings.EqualFold(p.Name(), name):
			named = append(named, p)
		case p.PortPriority(uint16(o.Port)):
			byPort = append(byPort, p)
		}
	}
	slices.SortStableFunc(byPort, func(a, b plugins.Plugin) int { return a.Priority() - b.Priority() })
	candidates := append(named, byPort...)
	for _, p := range candidates[:min(len(candidates), maxPlugins)] {
		if ctx.Err() != nil {
			return
		}
		if svc := runPlugin(ctx, p, o, overTLS, dial); svc != nil {
			apply(o, svc)
			return
		}
	}
}

func runPlugin(ctx context.Context, p plugins.Plugin, o *Observation, overTLS bool, dial dialFunc) (svc *plugins.Service) {
	addr, err := netip.ParseAddr(o.IP)
	if err != nil {
		return nil
	}
	target := plugins.Target{Address: netip.AddrPortFrom(addr, uint16(o.Port)), Host: o.Hostname}
	conn, err := dial(ctx, target.Address.String(), pluginTimeout)
	if err != nil {
		return nil
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if overTLS {
		tc := tls.Client(conn, pluginTLS(o.Hostname))
		_ = tc.SetDeadline(time.Now().Add(pluginTimeout))
		if err := tc.Handshake(); err != nil {
			return nil
		}
		_ = tc.SetDeadline(time.Time{})
		conn = tc
	}
	defer func() {
		if recover() != nil {
			svc = nil
		}
	}()
	svc, err = p.Run(conn, pluginTimeout, target)
	if err != nil {
		return nil
	}
	return svc
}

// pluginTLS 启用 TLS 1.0 及全量套件且跳过证书校验, 以识别自签名或低版本 TLS 服务.
func pluginTLS(hostname string) *tls.Config {
	suites := []uint16{}
	for _, s := range tls.CipherSuites() {
		suites = append(suites, s.ID)
	}
	for _, s := range tls.InsecureCipherSuites() {
		suites = append(suites, s.ID)
	}
	cfg := &tls.Config{
		InsecureSkipVerify: true, //nolint:gosec // 测绘识别自签名与过期证书的服务
		MinVersion:         tls.VersionTLS10,
		CipherSuites:       suites,
	}
	if net.ParseIP(hostname) == nil {
		cfg.ServerName = hostname
	}
	return cfg
}

// apply 仅写入协议名; 产品与版本由指纹规则 (Observation.ApplyRules) 识别.
func apply(o *Observation, s *plugins.Service) {
	if p := strings.ToLower(strings.TrimSpace(s.Protocol)); p != "" {
		o.Protocol = p
	}
}
