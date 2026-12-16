-- 删去没有任何写入方的列: 各详情表与图节点表的 deleted_at (从未软删), 以及除 dispatches 与 goals 外各表的 remark.
-- +goose Up
ALTER TABLE dispatches DROP COLUMN deleted_at;
ALTER TABLE goal_reviews DROP COLUMN deleted_at;
ALTER TABLE goals DROP COLUMN deleted_at;
ALTER TABLE graph_nodes DROP COLUMN deleted_at;
ALTER TABLE hypotheses DROP COLUMN deleted_at;
ALTER TABLE knowledge DROP COLUMN deleted_at;
ALTER TABLE logs DROP COLUMN deleted_at;
ALTER TABLE tasks DROP COLUMN deleted_at;

ALTER TABLE execution_submissions DROP COLUMN remark;
ALTER TABLE goal_reviews DROP COLUMN remark;
ALTER TABLE graph_nodes DROP COLUMN remark;
ALTER TABLE hypotheses DROP COLUMN remark;
ALTER TABLE knowledge DROP COLUMN remark;
ALTER TABLE logs DROP COLUMN remark;
ALTER TABLE tasks DROP COLUMN remark;

-- +goose Down
-- 加回的是空列 (列序在表尾): 这些列从未写入, 没有数据可恢复.
ALTER TABLE tasks ADD COLUMN remark text DEFAULT ''::text NOT NULL;
ALTER TABLE logs ADD COLUMN remark text DEFAULT ''::text NOT NULL;
ALTER TABLE knowledge ADD COLUMN remark text DEFAULT ''::text NOT NULL;
ALTER TABLE hypotheses ADD COLUMN remark text DEFAULT ''::text NOT NULL;
ALTER TABLE graph_nodes ADD COLUMN remark text DEFAULT ''::text NOT NULL;
ALTER TABLE goal_reviews ADD COLUMN remark text DEFAULT ''::text NOT NULL;
ALTER TABLE execution_submissions ADD COLUMN remark text DEFAULT ''::text NOT NULL;

ALTER TABLE tasks ADD COLUMN deleted_at timestamp with time zone;
ALTER TABLE logs ADD COLUMN deleted_at timestamp with time zone;
ALTER TABLE knowledge ADD COLUMN deleted_at timestamp with time zone;
ALTER TABLE hypotheses ADD COLUMN deleted_at timestamp with time zone;
ALTER TABLE graph_nodes ADD COLUMN deleted_at timestamp with time zone;
ALTER TABLE goals ADD COLUMN deleted_at timestamp with time zone;
ALTER TABLE goal_reviews ADD COLUMN deleted_at timestamp with time zone;
ALTER TABLE dispatches ADD COLUMN deleted_at timestamp with time zone;
