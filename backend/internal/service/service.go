// Package service 业务逻辑层。不依赖 HTTP 框架，入参出参都是普通结构体，以后桌面端可直接复用
package service

import (
	"errors"
	"fmt"
	"sync"

	"gorm.io/gorm"

	"berthport/internal/configsync"
	"berthport/internal/core"
	"berthport/internal/store"
)

// 错误类型，api 层据此映射 HTTP 状态和业务错误码
const (
	KindInvalid = iota + 1
	KindNotFound
	KindConflict
	KindParse
)

type Error struct {
	Kind int
	Msg  string
}

func (e *Error) Error() string { return e.Msg }

func errInvalid(format string, a ...any) error {
	return &Error{Kind: KindInvalid, Msg: fmt.Sprintf(format, a...)}
}

func errNotFound(what string) error {
	return &Error{Kind: KindNotFound, Msg: what + "不存在"}
}

func errConflict(format string, a ...any) error {
	return &Error{Kind: KindConflict, Msg: fmt.Sprintf(format, a...)}
}

func errParse(format string, a ...any) error {
	return &Error{Kind: KindParse, Msg: fmt.Sprintf(format, a...)}
}

// notFoundOr 把 gorm 的 ErrRecordNotFound 转为业务错误
func notFoundOr(err error, what string) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return errNotFound(what)
	}
	return err
}

type Service struct {
	Sync *configsync.Engine
	db   *gorm.DB

	mu       sync.RWMutex
	onChange func()

	subLocks sync.Map // 订阅 ID -> *sync.Mutex，防止同一订阅并发刷新

	core     *core.Manager
	reserved map[int]bool // 不能分配给端口绑定的端口（管理后台自身等）
}

func New(db *gorm.DB) *Service {
	s := &Service{db: db, reserved: map[int]bool{}}
	s.Sync = configsync.New(db, s.changed)
	return s
}

// ReservePorts 登记不能分配给端口绑定的端口
func (s *Service) ReservePorts(ports ...int) {
	for _, p := range ports {
		s.reserved[p] = true
	}
}

// OnChange 注册"影响内核配置的数据发生变化"时的回调，第 4 阶段由内核管理器使用
func (s *Service) OnChange(fn func()) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

func (s *Service) changed() {
	s.mu.RLock()
	fn := s.onChange
	s.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

// Page 分页结果
type Page[T any] struct {
	Items []T   `json:"items"`
	Total int64 `json:"total"`
	Page  int   `json:"page"`
	Size  int   `json:"size"`
}

type PageQuery struct {
	Page int `form:"page"`
	Size int `form:"size"`
}

func (q *PageQuery) normalize() {
	if q.Page < 1 {
		q.Page = 1
	}
	if q.Size < 1 {
		q.Size = 20
	}
	if q.Size > 500 {
		q.Size = 500
	}
}

func (q *PageQuery) offset() int { return (q.Page - 1) * q.Size }

// ---------- 级联删除（见 docs/架构说明.md 4.4） ----------

func deleteNodesTx(tx *gorm.DB, ids []uint) error {
	if len(ids) == 0 {
		return nil
	}
	steps := []func() error{
		func() error { return tx.Where("node_id IN ?", ids).Delete(&store.NodeTag{}).Error },
		func() error { return tx.Where("node_id IN ?", ids).Delete(&store.GroupMember{}).Error },
		func() error {
			return tx.Model(&store.ProxyGroup{}).Where("selected_node_id IN ?", ids).
				Update("selected_node_id", nil).Error
		},
		func() error {
			return tx.Where("target_type = ? AND target_id IN ?", store.TargetNode, ids).
				Delete(&store.PortBinding{}).Error
		},
		func() error { return tx.Delete(&store.Node{}, ids).Error },
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

func deleteGroupTx(tx *gorm.DB, id uint) error {
	if err := tx.Where("group_id = ?", id).Delete(&store.GroupMember{}).Error; err != nil {
		return err
	}
	if err := tx.Where("target_type = ? AND target_id = ?", store.TargetGroup, id).
		Delete(&store.PortBinding{}).Error; err != nil {
		return err
	}
	return tx.Delete(&store.ProxyGroup{}, id).Error
}

// PortRef 端口绑定的简要信息，用于删除前的影响范围提示
type PortRef struct {
	ID   uint   `json:"id"`
	Port int    `json:"port"`
	Name string `json:"name"`
}

func (s *Service) portsOf(targetType string, ids []uint) ([]PortRef, error) {
	var refs []PortRef
	err := s.db.Model(&store.PortBinding{}).
		Where("target_type = ? AND target_id IN ?", targetType, ids).
		Order("port").Find(&refs).Error
	return refs, err
}
