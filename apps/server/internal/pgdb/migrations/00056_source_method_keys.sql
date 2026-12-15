-- 系统写入的派生与提取方法改存英文键, 由控制台按键翻译; 会话写入的自由文本保持原样.
-- +goose Up

UPDATE hosts SET source_method = CASE source_method
    WHEN 'DNS' THEN 'dns'
    WHEN 'CNAME' THEN 'cname'
    WHEN '证书' THEN 'cert'
    WHEN '源站' THEN 'origin'
END
WHERE source_method IN ('DNS', 'CNAME', '证书', '源站');

UPDATE resources SET source_method = CASE source_method
    WHEN '文件配置' THEN 'config_file'
    WHEN '进程环境' THEN 'process_env'
    WHEN '命令历史' THEN 'shell_history'
    WHEN '容器环境' THEN 'container_env'
END
WHERE source_method IN ('文件配置', '进程环境', '命令历史', '容器环境');

-- +goose Down

UPDATE hosts SET source_method = CASE source_method
    WHEN 'dns' THEN 'DNS'
    WHEN 'cname' THEN 'CNAME'
    WHEN 'cert' THEN '证书'
    WHEN 'origin' THEN '源站'
END
WHERE source_method IN ('dns', 'cname', 'cert', 'origin');

UPDATE resources SET source_method = CASE source_method
    WHEN 'config_file' THEN '文件配置'
    WHEN 'process_env' THEN '进程环境'
    WHEN 'shell_history' THEN '命令历史'
    WHEN 'container_env' THEN '容器环境'
END
WHERE source_method IN ('config_file', 'process_env', 'shell_history', 'container_env');
