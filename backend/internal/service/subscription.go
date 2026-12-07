package service

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"berthport/internal/parser"
	"berthport/internal/store"
)

const (
	subFetchTimeout = 30 * time.Second
	subMaxBody      = 10 << 20
	subRetryAfter   = 10 * time.Minute
)

type SubscriptionInput struct {
	Name              string `json:"name"`
	URL               string `json:"url"`
	UserAgent         string `json:"user_agent"`
	UpdateIntervalMin *int   `json:"update_interval_min"`
	Enabled           *bool  `json:"enabled"`
	// 仅新建时有效：是否自动创建同名标签，默认 true
	AutoTag *bool `json:"auto_tag"`
	// 仅编辑时有效：自动标签，0 表示取消自动打标签
	TagID *uint `json:"tag_id"`
}

type SubscriptionView struct {
	store.Subscription
	NodeCount  int64 `json:"node_count"`
	StaleCount int64 `json:"stale_count"`
}

type RefreshResult struct {
	Added      int `json:"added"`
	Updated    int `json:"updated"`
	Stale      int `json:"stale"`
	Duplicated int `json:"duplicated"` // 与其他来源的节点重复而跳过
	Failed     int `json:"failed"`
}

func (s *Service) ListSubscriptions() ([]SubscriptionView, error) {
	var views []SubscriptionView
	err := s.db.Model(&store.Subscription{}).
		Select(`subscriptions.*,
			(SELECT COUNT(*) FROM nodes WHERE nodes.subscription_id = subscriptions.id) AS node_count,
			(SELECT COUNT(*) FROM nodes WHERE nodes.subscription_id = subscriptions.id AND nodes.status = ?) AS stale_count`,
			store.NodeStatusStale).
		Order("subscriptions.id").Scan(&views).Error
	return nonNil(views), err
}

func (s *Service) getSubscription(id uint) (*store.Subscription, error) {
	var sub store.Subscription
	if err := s.db.First(&sub, id).Error; err != nil {
		return nil, notFoundOr(err, "订阅")
	}
	return &sub, nil
}

func (s *Service) validateSubscription(in *SubscriptionInput, excludeID uint) error {
	in.Name = strings.TrimSpace(in.Name)
	in.URL = strings.TrimSpace(in.URL)
	if in.Name == "" {
		return errInvalid("订阅名称不能为空")
	}
	u, err := url.Parse(in.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errInvalid("订阅地址必须是 http 或 https 链接")
	}
	if in.UpdateIntervalMin != nil && *in.UpdateIntervalMin < 0 {
		return errInvalid("更新间隔不能为负数")
	}
	var count int64
	if err := s.db.Model(&store.Subscription{}).Where("name = ? AND id <> ?", in.Name, excludeID).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return errConflict("订阅已存在: %s", in.Name)
	}
	return nil
}

// CreateSubscription 创建订阅并立即拉取一次；拉取失败不影响创建，错误记在 last_error
func (s *Service) CreateSubscription(ctx context.Context, in SubscriptionInput) (*store.Subscription, *RefreshResult, error) {
	if err := s.validateSubscription(&in, 0); err != nil {
		return nil, nil, err
	}
	interval := s.settingInt(SetSubDefaultMinutes)
	if in.UpdateIntervalMin != nil {
		interval = *in.UpdateIntervalMin
	}
	sub := store.Subscription{
		Name: in.Name, URL: in.URL, UserAgent: strings.TrimSpace(in.UserAgent),
		UpdateIntervalMin: interval, Enabled: in.Enabled == nil || *in.Enabled,
	}

	err := s.db.Transaction(func(tx *gorm.DB) error {
		if in.AutoTag == nil || *in.AutoTag {
			// 已有同名标签则直接复用
			var tag store.Tag
			if err := tx.Where(store.Tag{Name: in.Name}).FirstOrCreate(&tag).Error; err != nil {
				return err
			}
			sub.TagID = &tag.ID
		}
		return tx.Create(&sub).Error
	})
	if err != nil {
		return nil, nil, err
	}

	res, refreshErr := s.RefreshSubscription(ctx, sub.ID)
	if refreshErr != nil {
		slog.Warn("initial subscription refresh failed", "id", sub.ID, "err", refreshErr)
	}
	created, err := s.getSubscription(sub.ID)
	if err != nil {
		return nil, nil, err
	}
	return created, res, nil
}

func (s *Service) UpdateSubscription(id uint, in SubscriptionInput) (*store.Subscription, error) {
	if _, err := s.getSubscription(id); err != nil {
		return nil, err
	}
	if err := s.validateSubscription(&in, id); err != nil {
		return nil, err
	}
	cols := map[string]any{"name": in.Name, "url": in.URL, "user_agent": strings.TrimSpace(in.UserAgent)}
	if in.UpdateIntervalMin != nil {
		cols["update_interval_min"] = *in.UpdateIntervalMin
	}
	if in.Enabled != nil {
		cols["enabled"] = *in.Enabled
	}
	if in.TagID != nil {
		if *in.TagID == 0 {
			cols["tag_id"] = nil
		} else {
			var count int64
			if err := s.db.Model(&store.Tag{}).Where("id = ?", *in.TagID).Count(&count).Error; err != nil {
				return nil, err
			}
			if count == 0 {
				return nil, errNotFound("标签")
			}
			cols["tag_id"] = *in.TagID
		}
	}
	if err := s.db.Model(&store.Subscription{}).Where("id = ?", id).Updates(cols).Error; err != nil {
		return nil, err
	}
	return s.getSubscription(id)
}

// DeleteSubscription deleteNodes=false 时保留节点，转为普通导入的节点
func (s *Service) DeleteSubscription(id uint, deleteNodes bool) error {
	if _, err := s.getSubscription(id); err != nil {
		return err
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if deleteNodes {
			var ids []uint
			if err := tx.Model(&store.Node{}).Where("subscription_id = ?", id).Pluck("id", &ids).Error; err != nil {
				return err
			}
			if err := deleteNodesTx(tx, ids); err != nil {
				return err
			}
		} else {
			err := tx.Model(&store.Node{}).Where("subscription_id = ?", id).
				Updates(map[string]any{"subscription_id": nil, "source": store.SourceImport}).Error
			if err != nil {
				return err
			}
		}
		return tx.Delete(&store.Subscription{}, id).Error
	})
	if err != nil {
		return err
	}
	s.subLocks.Delete(id)
	s.changed()
	return nil
}

// CleanStale 删除该订阅下已失效的节点，返回删除数量
func (s *Service) CleanStale(id uint) (int, error) {
	if _, err := s.getSubscription(id); err != nil {
		return 0, err
	}
	var ids []uint
	if err := s.db.Model(&store.Node{}).Where("subscription_id = ? AND status = ?", id, store.NodeStatusStale).
		Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if err := s.db.Transaction(func(tx *gorm.DB) error { return deleteNodesTx(tx, ids) }); err != nil {
		return 0, err
	}
	if len(ids) > 0 {
		s.changed()
	}
	return len(ids), nil
}

// RefreshSubscription 拉取并合并订阅节点，规则见 PRD IMP-07：
// 按指纹匹配——新的添加；本订阅已有的更新；不再出现的标记为已失效；与其他来源重复的跳过
func (s *Service) RefreshSubscription(ctx context.Context, id uint) (*RefreshResult, error) {
	lock, _ := s.subLocks.LoadOrStore(id, &sync.Mutex{})
	lock.(*sync.Mutex).Lock()
	defer lock.(*sync.Mutex).Unlock()

	sub, err := s.getSubscription(id)
	if err != nil {
		return nil, err
	}

	res, info, err := s.fetchAndMerge(ctx, sub)
	now := time.Now()
	cols := map[string]any{"last_error": ""}
	if err != nil {
		cols["last_error"] = err.Error()
	} else {
		cols["last_updated_at"] = now
		if info != nil {
			cols["upload_bytes"], cols["download_bytes"], cols["total_bytes"], cols["expire_at"] =
				info.upload, info.download, info.total, info.expire
		}
	}
	if uerr := s.db.Model(&store.Subscription{}).Where("id = ? AND url = ? AND user_agent = ?", id, sub.URL, sub.UserAgent).Updates(cols).Error; uerr != nil && err == nil {
		err = uerr
	}
	if err != nil {
		return nil, err
	}
	if res.Added+res.Updated+res.Stale > 0 {
		s.changed()
	}
	return res, nil
}

type subInfo struct {
	upload, download, total *int64
	expire                  *time.Time
}

func (s *Service) fetchAndMerge(ctx context.Context, sub *store.Subscription) (*RefreshResult, *subInfo, error) {
	body, info, err := s.fetchSubscription(ctx, sub)
	if err != nil {
		return nil, nil, err
	}
	parsed, err := parser.ParseContent(body)
	if err != nil {
		return nil, nil, err
	}

	res := &RefreshResult{}
	var proxies []*parser.Proxy
	for _, it := range parsed.Items {
		if it.Proxy == nil {
			res.Failed++
			continue
		}
		proxies = append(proxies, it.Proxy)
	}
	// 订阅临时返回空内容时，不应把全部节点标记为失效
	if len(proxies) == 0 {
		return nil, nil, fmt.Errorf("订阅中没有可用的节点（解析失败 %d 条）", res.Failed)
	}

	fps := make([]string, len(proxies))
	for i, p := range proxies {
		fps[i] = parser.Fingerprint(p)
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		// A remote restore or edit may have replaced this feed while the request was in flight.
		var current store.Subscription
		if err := tx.First(&current, sub.ID).Error; err != nil {
			return notFoundOr(err, "订阅")
		}
		if current.URL != sub.URL || current.UserAgent != sub.UserAgent {
			return errConflict("订阅配置已变化，请重新刷新")
		}
		sub.TagID = current.TagID
		existing, err := nodesByFingerprint(tx, fps)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		var newIDs []uint
		var keepIDs []uint
		for i, p := range proxies {
			fp := fps[i]
			if seen[fp] {
				continue
			}
			seen[fp] = true

			n, ok := existing[fp]
			if !ok {
				n = store.Node{
					Name: p.Name, OriginalName: p.Name, Protocol: p.Protocol, Server: p.Server, Port: p.Port,
					Config: encodeConfig(p.Config), Fingerprint: fp, RawURI: p.Raw, Source: store.SourceSubscription,
					SubscriptionID: &sub.ID, Status: store.NodeStatusActive, Enabled: true,
				}
				if err := tx.Create(&n).Error; err != nil {
					return err
				}
				res.Added++
				newIDs = append(newIDs, n.ID)
				keepIDs = append(keepIDs, n.ID)
				continue
			}
			if n.SubscriptionID == nil || *n.SubscriptionID != sub.ID {
				res.Duplicated++
				continue
			}

			cols := map[string]any{
				"original_name": p.Name, "config": encodeConfig(p.Config), "status": store.NodeStatusActive,
			}
			if p.Raw != "" {
				cols["raw_uri"] = p.Raw
			}
			// 用户没改过名字时，显示名称跟随订阅
			if n.Name == n.OriginalName {
				cols["name"] = p.Name
			}
			if err := tx.Model(&store.Node{}).Where("id = ?", n.ID).Updates(cols).Error; err != nil {
				return err
			}
			res.Updated++
			keepIDs = append(keepIDs, n.ID)
		}

		stale := tx.Model(&store.Node{}).
			Where("subscription_id = ? AND status = ? AND id NOT IN ?", sub.ID, store.NodeStatusActive, append(keepIDs, 0)).
			Update("status", store.NodeStatusStale)
		if stale.Error != nil {
			return stale.Error
		}
		res.Stale = int(stale.RowsAffected)

		// 只给新增节点打自动标签，用户手动去掉的标签不会被重新加上
		if sub.TagID != nil {
			return addTagsTx(tx, newIDs, []uint{*sub.TagID})
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return res, info, nil
}

func (s *Service) fetchSubscription(ctx context.Context, sub *store.Subscription) ([]byte, *subInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, subFetchTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sub.URL, nil)
	if err != nil {
		return nil, nil, err
	}
	ua := sub.UserAgent
	if ua == "" {
		ua = s.settingString(SetSubDefaultUA)
	}
	req.Header.Set("User-Agent", ua)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("拉取订阅失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("拉取订阅失败: HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, subMaxBody+1))
	if err != nil {
		return nil, nil, fmt.Errorf("读取订阅内容失败: %w", err)
	}
	if len(body) > subMaxBody {
		return nil, nil, fmt.Errorf("订阅内容超过 %d MB", subMaxBody>>20)
	}
	return body, parseSubInfo(resp.Header.Get("subscription-userinfo")), nil
}

// parseSubInfo 解析 subscription-userinfo: upload=1; download=2; total=3; expire=1700000000
func parseSubInfo(h string) *subInfo {
	if h == "" {
		return nil
	}
	info := &subInfo{}
	for _, part := range strings.Split(h, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			continue
		}
		switch strings.ToLower(k) {
		case "upload":
			info.upload = &n
		case "download":
			info.download = &n
		case "total":
			info.total = &n
		case "expire":
			if n > 0 {
				t := time.Unix(n, 0)
				info.expire = &t
			}
		}
	}
	return info
}

// ---------- 定时更新 ----------

// RunScheduler 每分钟检查一次到期的订阅；失败的订阅 10 分钟后重试。阻塞直到 ctx 结束
func (s *Service) RunScheduler(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	retryAt := map[uint]time.Time{}

	for {
		s.refreshDue(ctx, retryAt)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) refreshDue(ctx context.Context, retryAt map[uint]time.Time) {
	var subs []store.Subscription
	if err := s.db.Where("enabled = ? AND update_interval_min > 0", true).Find(&subs).Error; err != nil {
		slog.Error("load subscriptions failed", "err", err)
		return
	}
	now := time.Now()
	for _, sub := range subs {
		if ctx.Err() != nil {
			return
		}
		if t, ok := retryAt[sub.ID]; ok && now.Before(t) {
			continue
		}
		due := sub.LastUpdatedAt == nil ||
			now.Sub(*sub.LastUpdatedAt) >= time.Duration(sub.UpdateIntervalMin)*time.Minute
		if !due {
			continue
		}
		res, err := s.RefreshSubscription(ctx, sub.ID)
		if err != nil {
			retryAt[sub.ID] = now.Add(subRetryAfter)
			slog.Warn("subscription refresh failed", "id", sub.ID, "name", sub.Name, "err", err)
			continue
		}
		delete(retryAt, sub.ID)
		slog.Info("subscription refreshed", "id", sub.ID, "name", sub.Name,
			"added", res.Added, "updated", res.Updated, "stale", res.Stale)
	}
}
