package store

import (
	"time"

	"gorm.io/datatypes"
)

// Model 所有表共用的字段
type Model struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	SyncID    string    `gorm:"size:80" json:"-"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// 节点来源
const (
	SourceManual       = "manual"
	SourceImport       = "import"
	SourceSubscription = "subscription"
)

// 节点状态
const (
	NodeStatusActive = "active"
	NodeStatusStale  = "stale"
)

// Node 代理节点。Config 采用 mihomo proxy 字段格式（不含 name/type/server/port）
type Node struct {
	Model
	Name         string         `gorm:"size:255;not null" json:"name"`
	OriginalName string         `gorm:"size:255;not null" json:"original_name"`
	Protocol     string         `gorm:"size:32;not null;index" json:"protocol"`
	Server       string         `gorm:"size:255;not null" json:"server"`
	Port         int            `gorm:"not null" json:"port"`
	Config       datatypes.JSON `gorm:"not null" json:"config"`
	Fingerprint  string         `gorm:"size:64;not null;uniqueIndex" json:"fingerprint"`
	// RawURI 导入时的原始分享链接（含密码等敏感信息，不随列表返回）；配置被修改后清空
	RawURI         string     `gorm:"type:text" json:"-"`
	Source         string     `gorm:"size:16;not null" json:"source"`
	SubscriptionID *uint      `gorm:"index" json:"subscription_id"`
	Status         string     `gorm:"size:16;not null;default:active" json:"status"`
	Enabled        bool       `gorm:"not null" json:"enabled"`
	Sort           int        `gorm:"not null;default:0" json:"sort"`
	LastDelayMs    *int       `json:"last_delay_ms"`
	LastTestedAt   *time.Time `json:"last_tested_at"`
}

type Tag struct {
	Model
	Name  string `gorm:"size:64;not null;uniqueIndex" json:"name"`
	Color string `gorm:"size:16" json:"color"`
}

type NodeTag struct {
	NodeID uint `gorm:"primaryKey;autoIncrement:false"`
	TagID  uint `gorm:"primaryKey;autoIncrement:false;index"`
}

// 分组策略
const (
	StrategySelect      = "select"
	StrategyURLTest     = "url-test"
	StrategyFallback    = "fallback"
	StrategyLoadBalance = "load-balance"
)

// ProxyGroup 分组。AutoRule 见 GroupAutoRule
type ProxyGroup struct {
	Model
	Name           string         `gorm:"size:128;not null;uniqueIndex" json:"name"`
	Strategy       string         `gorm:"size:16;not null" json:"strategy"`
	TestURL        string         `gorm:"size:512" json:"test_url"`
	IntervalSec    int            `gorm:"not null;default:300" json:"interval_sec"`
	ToleranceMs    int            `gorm:"not null;default:50" json:"tolerance_ms"`
	LBStrategy     string         `gorm:"size:32" json:"lb_strategy"`
	AutoRule       datatypes.JSON `json:"auto_rule"`
	SelectedNodeID *uint          `json:"selected_node_id"`
	Enabled        bool           `gorm:"not null" json:"enabled"`
	Sort           int            `gorm:"not null;default:0" json:"sort"`
}

// GroupAutoRule 分组自动收集成员的规则，存于 ProxyGroup.AutoRule
type GroupAutoRule struct {
	Match           string `json:"match"` // any / all
	TagIDs          []uint `json:"tag_ids"`
	SubscriptionIDs []uint `json:"subscription_ids"`
	NameRegex       string `json:"name_regex"`
}

// GroupMember 分组的手动成员
type GroupMember struct {
	GroupID uint `gorm:"primaryKey;autoIncrement:false"`
	NodeID  uint `gorm:"primaryKey;autoIncrement:false;index"`
	Sort    int  `gorm:"not null;default:0"`
}

type Subscription struct {
	Model
	Name              string     `gorm:"size:128;not null;uniqueIndex" json:"name"`
	URL               string     `gorm:"size:2048;not null" json:"url"`
	UserAgent         string     `gorm:"size:255" json:"user_agent"`
	UpdateIntervalMin int        `gorm:"not null;default:720" json:"update_interval_min"`
	TagID             *uint      `json:"tag_id"`
	Enabled           bool       `gorm:"not null" json:"enabled"`
	LastUpdatedAt     *time.Time `json:"last_updated_at"`
	LastError         string     `gorm:"type:text" json:"last_error"`
	UploadBytes       *int64     `json:"upload_bytes"`
	DownloadBytes     *int64     `json:"download_bytes"`
	TotalBytes        *int64     `json:"total_bytes"`
	ExpireAt          *time.Time `json:"expire_at"`
}

// 端口绑定目标类型
const (
	TargetNode  = "node"
	TargetGroup = "group"
)

type PortBinding struct {
	Model
	Name       string `gorm:"size:128" json:"name"`
	Port       int    `gorm:"not null;uniqueIndex" json:"port"`
	TargetType string `gorm:"size:8;not null;index:idx_port_target" json:"target_type"`
	TargetID   uint   `gorm:"not null;index:idx_port_target" json:"target_id"`
	ListenLAN  *bool  `json:"listen_lan"` // nil 表示跟随全局设置
	AuthUser   string `gorm:"size:128" json:"auth_user"`
	AuthPass   string `gorm:"size:128" json:"auth_pass"`
	UDP        bool   `gorm:"not null" json:"udp"`
	Enabled    bool   `gorm:"not null" json:"enabled"`
}

// Setting 键值对设置，Value 为 JSON 编码。列名用 name 而非 key（key 是 MySQL 保留字）
type Setting struct {
	Key   string `gorm:"column:name;primaryKey;size:64" json:"key"`
	Value string `gorm:"type:text;not null" json:"value"`
}

// SyncEntry stores device-local sync configuration, baselines and recovery points.
// datatypes.JSON maps large documents correctly on all supported databases.
type SyncEntry struct {
	Key   string         `gorm:"column:entry_key;primaryKey;size:255"`
	Value datatypes.JSON `gorm:"not null"`
}

func allModels() []any {
	return []any{
		&Node{}, &Tag{}, &NodeTag{}, &ProxyGroup{}, &GroupMember{},
		&Subscription{}, &PortBinding{}, &Setting{}, &SyncEntry{},
	}
}
