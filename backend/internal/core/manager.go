package core

import (
	"context"
	"log/slog"
	"maps"
	"sync"
	"time"
)

const (
	applyDebounce = 300 * time.Millisecond
	logBacklog    = 300
)

// Loader 按内核能力从数据库构建 Snapshot；pre 为生成阶段就已确定状态的端口（停用 / 目标不可用等）
type Loader func(caps Capabilities) (snap *Snapshot, pre map[uint]PortState, err error)

// Factory 创建指定类型的内核
type Factory func(kind Kind) (Core, error)

// 事件类型（通过 /api/v1/events 推送）
const (
	EventLog    = "core.log"
	EventStatus = "core.status"
)

type Event struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

type LogEntry struct {
	Time  time.Time `json:"time"`
	Level string    `json:"level"`
	Msg   string    `json:"msg"`
}

type Manager struct {
	factory Factory
	loader  Loader

	mu        sync.Mutex
	cur       Core
	status    Status
	lastSnap  *Snapshot
	startedAt *time.Time

	dirty chan struct{}

	hubMu sync.Mutex
	subs  map[chan Event]struct{}
	logs  []LogEntry
}

func NewManager(factory Factory, loader Loader) *Manager {
	return &Manager{
		factory: factory,
		loader:  loader,
		dirty:   make(chan struct{}, 1),
		subs:    map[chan Event]struct{}{},
	}
}

// Start 创建内核并首次应用配置
func (m *Manager) Start(ctx context.Context, kind Kind) error {
	c, err := m.factory(kind)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.cur = c
	m.status = Status{Kind: kind}
	m.mu.Unlock()
	return m.ApplyNow(ctx)
}

// Run 后台循环：合并短时间内的多次变更后再下发。阻塞直到 ctx 结束，退出时停止内核
func (m *Manager) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			m.mu.Lock()
			if m.cur != nil {
				_ = m.cur.Stop()
			}
			m.mu.Unlock()
			return
		case <-m.dirty:
		}

		timer := time.NewTimer(applyDebounce)
	debounce:
		for {
			select {
			case <-m.dirty:
				timer.Reset(applyDebounce)
			case <-timer.C:
				break debounce
			case <-ctx.Done():
				timer.Stop()
				break debounce
			}
		}
		if ctx.Err() == nil {
			if err := m.ApplyNow(ctx); err != nil {
				slog.Warn("apply core config failed", "err", err)
			}
		}
	}
}

// MarkDirty 通知"配置相关数据已变化"，由 Run 循环异步下发
func (m *Manager) MarkDirty() {
	select {
	case m.dirty <- struct{}{}:
	default:
	}
}

// ApplyNow 同步生成并应用配置
func (m *Manager) ApplyNow(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cur == nil {
		return nil
	}

	err := m.applyLocked(ctx)
	if err != nil {
		m.status.LastError = err.Error()
	} else {
		m.status.LastError = ""
	}
	m.publishStatusLocked()
	return err
}

func (m *Manager) applyLocked(ctx context.Context) error {
	snap, pre, err := m.loader(m.cur)
	if err != nil {
		return err
	}
	wasRunning := m.cur.Running()
	result, err := m.cur.Apply(ctx, snap)
	if err != nil {
		return err
	}
	now := time.Now()
	if !wasRunning || m.startedAt == nil {
		m.startedAt = &now
	}

	ports := make(map[uint]PortState, len(pre)+len(result.Ports))
	maps.Copy(ports, pre)
	maps.Copy(ports, result.Ports)
	m.status.NodeErrors = result.NodeErrors
	m.status.Ports = ports
	m.status.AppliedAt = &now
	m.lastSnap = snap
	return nil
}

// Switch 切换内核：先停旧内核再启动新内核；新内核启动失败时回退到旧内核
func (m *Manager) Switch(ctx context.Context, kind Kind) error {
	next, err := m.factory(kind)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	prev := m.cur
	if prev != nil {
		if err := prev.Stop(); err != nil {
			return err
		}
	}
	m.cur = next
	m.startedAt = nil
	m.status = Status{Kind: kind}
	if err := m.applyLocked(ctx); err != nil {
		_ = next.Stop()
		m.cur = prev
		if prev != nil {
			m.status.Kind = prev.Kind()
			_ = m.applyLocked(ctx)
		}
		m.status.LastError = "切换失败，已恢复原内核: " + err.Error()
		m.publishStatusLocked()
		return err
	}
	m.publishStatusLocked()
	return nil
}

// Restart 停止并重新启动当前内核
func (m *Manager) Restart(ctx context.Context) error {
	m.mu.Lock()
	if m.cur != nil {
		_ = m.cur.Stop()
	}
	m.startedAt = nil
	m.mu.Unlock()
	return m.ApplyNow(ctx)
}

// Core 返回当前内核
func (m *Manager) Core() Core {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cur
}

func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.statusLocked()
}

func (m *Manager) statusLocked() Status {
	st := m.status
	st.NodeErrors = maps.Clone(m.status.NodeErrors)
	st.Ports = maps.Clone(m.status.Ports)
	st.StartedAt = m.startedAt
	if m.cur != nil {
		st.Kind = m.cur.Kind()
		st.Running = m.cur.Running()
		st.Version = m.cur.Version()
		if st.Running && m.lastSnap != nil {
			st.Groups = map[uint]GroupStatus{}
			for _, g := range m.lastSnap.Groups {
				if now, ok := m.cur.GroupNow(g.ID); ok {
					st.Groups[g.ID] = GroupStatus{Now: now}
				}
			}
		}
	}
	return st
}

func (m *Manager) publishStatusLocked() {
	m.Publish(Event{Type: EventStatus, Data: m.statusLocked()})
}

// ---------- 事件订阅 ----------

// Log 内核日志入口（LogFunc），保留最近的日志供新订阅者查看
func (m *Manager) Log(level, msg string) {
	entry := LogEntry{Time: time.Now(), Level: level, Msg: msg}
	m.hubMu.Lock()
	m.logs = append(m.logs, entry)
	if len(m.logs) > logBacklog {
		m.logs = m.logs[len(m.logs)-logBacklog:]
	}
	m.hubMu.Unlock()
	m.Publish(Event{Type: EventLog, Data: entry})
}

func (m *Manager) RecentLogs() []LogEntry {
	m.hubMu.Lock()
	defer m.hubMu.Unlock()
	return append([]LogEntry(nil), m.logs...)
}

// Subscribe 订阅事件；消费过慢时丢弃事件，不阻塞内核
func (m *Manager) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 256)
	m.hubMu.Lock()
	m.subs[ch] = struct{}{}
	m.hubMu.Unlock()
	return ch, func() {
		m.hubMu.Lock()
		if _, ok := m.subs[ch]; ok {
			delete(m.subs, ch)
			close(ch)
		}
		m.hubMu.Unlock()
	}
}

func (m *Manager) Publish(ev Event) {
	m.hubMu.Lock()
	defer m.hubMu.Unlock()
	for ch := range m.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}
