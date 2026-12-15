-- 配置文件里提取主机的来源方法改存英文键 (同 00056), 由控制台按键翻译.
-- +goose Up

UPDATE hosts SET source_method = CASE source_method
    WHEN '反代配置' THEN 'proxy_config'
    WHEN '静态解析' THEN 'hosts_file'
END
WHERE source_method IN ('反代配置', '静态解析');

-- +goose Down

UPDATE hosts SET source_method = CASE source_method
    WHEN 'proxy_config' THEN '反代配置'
    WHEN 'hosts_file' THEN '静态解析'
END
WHERE source_method IN ('proxy_config', 'hosts_file');
