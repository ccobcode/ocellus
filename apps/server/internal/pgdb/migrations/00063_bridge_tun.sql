-- 网桥的 strict 更名为 tun: 组织默认网桥开启后, 容器流量经 TUN 网卡全部进入该网桥.
-- +goose Up

ALTER TABLE bridges RENAME COLUMN strict TO tun;

-- +goose Down

ALTER TABLE bridges RENAME COLUMN tun TO strict;
