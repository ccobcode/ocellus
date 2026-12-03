package session

import "time"

// Artifact 是工作空间内的不透明原始内容, 运行时仅保存引用, 媒体类型, 哈希, 来源与原始字节.
type Artifact struct {
	ID          int64     `json:"id"`
	Ref         string    `json:"ref"`
	WorkspaceID int64     `json:"workspace_id"`
	MediaType   string    `json:"media_type"`
	SHA256      string    `json:"sha256"`
	Source      string    `json:"source,omitempty"`
	Size        int       `json:"size"`
	Content     []byte    `json:"content,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}
