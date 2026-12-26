-- 漏洞只在确认时通知: 订阅 "发现" 的渠道改为订阅漏洞状态变化; 已通知过发现且不再是草稿的漏洞视为已通知确认, 不再重发.
-- +goose Up

UPDATE notification_channels
SET events = CASE WHEN 'finding_changed' = ANY(events) THEN array_remove(events, 'finding_found')
    ELSE array_replace(events, 'finding_found', 'finding_changed') END
WHERE 'finding_found' = ANY(events);

UPDATE notification_deliveries d SET event_key = replace(d.event_key, ':found', ':confirmed')
FROM findings f
WHERE d.event_key LIKE 'finding:%:found%' AND f.id = split_part(d.event_key, ':', 2)::bigint AND f.status <> 'draft';

-- +goose Down

UPDATE notification_deliveries SET event_key = replace(event_key, ':confirmed', ':found') WHERE event_key LIKE 'finding:%:confirmed%';
