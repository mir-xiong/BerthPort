package service

import (
	"encoding/json"
	"strings"

	"gorm.io/gorm"

	"berthport/internal/parser"
	"berthport/internal/store"
)

// MaskValue 敏感字段打码后的值；更新时提交该值表示"保持原值不变"
const MaskValue = "******"

// 需要打码的 config 字段
var sensitiveKeys = []string{"password", "uuid", "auth-str", "token", "obfs-password", "protocol-param"}

type TagBrief struct {
	ID    uint   `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

// NodeView 返回给前端的节点
type NodeView struct {
	store.Node
	Config map[string]any `json:"config"`
	Tags   []TagBrief     `json:"tags"`
	Groups []NodeGroup    `json:"groups"`
}

// NodeInput 新建 / 编辑节点
type NodeInput struct {
	Name     string         `json:"name"`
	Protocol string         `json:"protocol"`
	Server   string         `json:"server"`
	Port     int            `json:"port"`
	Config   map[string]any `json:"config"`
	Enabled  *bool          `json:"enabled"`
	TagIDs   []uint         `json:"tag_ids"`
	// TagNames 按名称打标签，不存在的标签在保存时创建
	TagNames []string `json:"tag_names"`
}

type NodeQuery struct {
	PageQuery
	Keyword        string `form:"keyword"`
	Protocol       string `form:"protocol"`
	TagID          uint   `form:"tag_id"`
	GroupID        uint   `form:"group_id"`
	SubscriptionID uint   `form:"subscription_id"`
	Status         string `form:"status"`
	Enabled        *bool  `form:"enabled"`
}

func decodeConfig(n *store.Node) map[string]any {
	cfg := map[string]any{}
	_ = json.Unmarshal(n.Config, &cfg)
	return cfg
}

func encodeConfig(cfg map[string]any) []byte {
	if cfg == nil {
		cfg = map[string]any{}
	}
	b, _ := json.Marshal(cfg)
	return b
}

func maskConfig(cfg map[string]any) {
	for _, k := range sensitiveKeys {
		if v, ok := cfg[k]; ok && !isEmpty(v) {
			cfg[k] = MaskValue
		}
	}
}

func isEmpty(v any) bool {
	s, ok := v.(string)
	return v == nil || (ok && s == "")
}

// ToProxy 把节点转为解析器的统一结构（明文）
func ToProxy(n *store.Node) *parser.Proxy {
	return &parser.Proxy{
		Name:     n.Name,
		Protocol: n.Protocol,
		Server:   n.Server,
		Port:     n.Port,
		Config:   decodeConfig(n),
		Raw:      n.RawURI,
	}
}

func (s *Service) nodeViews(nodes []store.Node, reveal bool) ([]NodeView, error) {
	ids := make([]uint, len(nodes))
	for i, n := range nodes {
		ids[i] = n.ID
	}
	tags, err := s.tagsOfNodes(ids)
	if err != nil {
		return nil, err
	}
	groups, err := s.groupsOfNodes(nodes, ids, tags)
	if err != nil {
		return nil, err
	}
	views := make([]NodeView, len(nodes))
	for i := range nodes {
		cfg := decodeConfig(&nodes[i])
		if !reveal {
			maskConfig(cfg)
		}
		id := nodes[i].ID
		views[i] = NodeView{Node: nodes[i], Config: cfg, Tags: nonNil(tags[id]), Groups: nonNil(groups[id])}
	}
	return views, nil
}

func (s *Service) tagsOfNodes(ids []uint) (map[uint][]TagBrief, error) {
	out := map[uint][]TagBrief{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []struct {
		NodeID uint
		TagBrief
	}
	err := s.db.Table("node_tags").
		Select("node_tags.node_id, tags.id, tags.name, tags.color").
		Joins("JOIN tags ON tags.id = node_tags.tag_id").
		Where("node_tags.node_id IN ?", ids).
		Order("tags.name").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.NodeID] = append(out[r.NodeID], r.TagBrief)
	}
	return out, nil
}

// ListNodes 分页查询节点
func (s *Service) ListNodes(q NodeQuery) (*Page[NodeView], error) {
	q.normalize()
	tx := s.db.Model(&store.Node{})

	if kw := strings.TrimSpace(q.Keyword); kw != "" {
		like := "%" + strings.ToLower(kw) + "%"
		tx = tx.Where("LOWER(name) LIKE ? OR LOWER(original_name) LIKE ? OR LOWER(server) LIKE ?", like, like, like)
	}
	if q.Protocol != "" {
		tx = tx.Where("protocol = ?", q.Protocol)
	}
	if q.TagID > 0 {
		tx = tx.Where("id IN (?)", s.db.Model(&store.NodeTag{}).Select("node_id").Where("tag_id = ?", q.TagID))
	}
	if q.SubscriptionID > 0 {
		tx = tx.Where("subscription_id = ?", q.SubscriptionID)
	}
	if q.Status != "" {
		tx = tx.Where("status = ?", q.Status)
	}
	if q.Enabled != nil {
		tx = tx.Where("enabled = ?", *q.Enabled)
	}
	if q.GroupID > 0 {
		members, err := s.GroupMembers(q.GroupID)
		if err != nil {
			return nil, err
		}
		ids := make([]uint, 0, len(members))
		for _, m := range members {
			ids = append(ids, m.NodeID)
		}
		tx = tx.Where("id IN ?", append(ids, 0))
	}

	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, err
	}
	var nodes []store.Node
	if err := tx.Order("sort, id").Offset(q.offset()).Limit(q.Size).Find(&nodes).Error; err != nil {
		return nil, err
	}
	views, err := s.nodeViews(nodes, false)
	if err != nil {
		return nil, err
	}
	return &Page[NodeView]{Items: views, Total: total, Page: q.Page, Size: q.Size}, nil
}

func (s *Service) getNode(id uint) (*store.Node, error) {
	var n store.Node
	if err := s.db.First(&n, id).Error; err != nil {
		return nil, notFoundOr(err, "节点")
	}
	return &n, nil
}

func (s *Service) GetNode(id uint, reveal bool) (*NodeView, error) {
	n, err := s.getNode(id)
	if err != nil {
		return nil, err
	}
	views, err := s.nodeViews([]store.Node{*n}, reveal)
	if err != nil {
		return nil, err
	}
	return &views[0], nil
}

// validateInput 校验并计算指纹；excludeID 为编辑时的自身 ID
func (s *Service) validateInput(in *NodeInput, excludeID uint) (*parser.Proxy, string, error) {
	p := &parser.Proxy{
		Name:     strings.TrimSpace(in.Name),
		Protocol: in.Protocol,
		Server:   strings.TrimSpace(in.Server),
		Port:     in.Port,
		Config:   in.Config,
	}
	if p.Config == nil {
		p.Config = map[string]any{}
	}
	if err := p.Validate(); err != nil {
		return nil, "", errInvalid("%s", err.Error())
	}
	fp := parser.Fingerprint(p)
	var dup store.Node
	if err := s.db.Where("fingerprint = ? AND id <> ?", fp, excludeID).Limit(1).Find(&dup).Error; err != nil {
		return nil, "", err
	}
	if dup.ID != 0 {
		return nil, "", errConflict("已存在相同的节点: %s (ID %d)", dup.Name, dup.ID)
	}
	return p, fp, nil
}

func (s *Service) CreateNode(in NodeInput) (*NodeView, error) {
	p, fp, err := s.validateInput(&in, 0)
	if err != nil {
		return nil, err
	}
	n := store.Node{
		Name: p.Name, OriginalName: p.Name, Protocol: p.Protocol, Server: p.Server, Port: p.Port,
		Config: encodeConfig(p.Config), Fingerprint: fp, Source: store.SourceManual,
		Status: store.NodeStatusActive, Enabled: in.Enabled == nil || *in.Enabled,
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&n).Error; err != nil {
			return err
		}
		tagIDs, err := ensureTagsTx(tx, in.TagIDs, in.TagNames)
		if err != nil {
			return err
		}
		return setNodeTagsTx(tx, n.ID, tagIDs)
	})
	if err != nil {
		return nil, err
	}
	s.changed()
	return s.GetNode(n.ID, false)
}

func (s *Service) UpdateNode(id uint, in NodeInput) (*NodeView, error) {
	n, err := s.getNode(id)
	if err != nil {
		return nil, err
	}
	// 提交打码值表示保持原值
	old := decodeConfig(n)
	for _, k := range sensitiveKeys {
		if in.Config[k] == MaskValue {
			in.Config[k] = old[k]
		}
	}
	p, fp, err := s.validateInput(&in, id)
	if err != nil {
		return nil, err
	}

	updates := map[string]any{
		"name": p.Name, "protocol": p.Protocol, "server": p.Server, "port": p.Port,
		"config": encodeConfig(p.Config), "fingerprint": fp,
	}
	// 配置变了，原始链接不再对应该节点
	if fp != n.Fingerprint {
		updates["raw_uri"] = ""
	}
	if in.Enabled != nil {
		updates["enabled"] = *in.Enabled
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(n).Updates(updates).Error; err != nil {
			return err
		}
		if in.TagIDs == nil && in.TagNames == nil {
			return nil
		}
		tagIDs, err := ensureTagsTx(tx, in.TagIDs, in.TagNames)
		if err != nil {
			return err
		}
		return setNodeTagsTx(tx, id, tagIDs)
	})
	if err != nil {
		return nil, err
	}
	s.changed()
	return s.GetNode(id, false)
}

func setNodeTagsTx(tx *gorm.DB, nodeID uint, tagIDs []uint) error {
	if err := tx.Where("node_id = ?", nodeID).Delete(&store.NodeTag{}).Error; err != nil {
		return err
	}
	return addTagsTx(tx, []uint{nodeID}, tagIDs)
}

func addTagsTx(tx *gorm.DB, nodeIDs, tagIDs []uint) error {
	if len(nodeIDs) == 0 || len(tagIDs) == 0 {
		return nil
	}
	var count int64
	if err := tx.Model(&store.Tag{}).Where("id IN ?", tagIDs).Count(&count).Error; err != nil {
		return err
	}
	if int(count) != len(uniq(tagIDs)) {
		return errInvalid("包含不存在的标签")
	}
	rows := make([]store.NodeTag, 0, len(nodeIDs)*len(tagIDs))
	for _, n := range nodeIDs {
		for _, t := range uniq(tagIDs) {
			rows = append(rows, store.NodeTag{NodeID: n, TagID: t})
		}
	}
	return tx.Clauses(onConflictIgnore()).Create(&rows).Error
}

// NodeImpact 删除节点前的影响范围
type NodeImpact struct {
	Ports  []PortRef `json:"ports"`
	Groups []string  `json:"groups"`
}

func (s *Service) NodeImpact(ids []uint) (*NodeImpact, error) {
	ports, err := s.portsOf(store.TargetNode, ids)
	if err != nil {
		return nil, err
	}
	var groups []string
	err = s.db.Model(&store.ProxyGroup{}).
		Where("id IN (?)", s.db.Model(&store.GroupMember{}).Select("group_id").Where("node_id IN ?", ids)).
		Order("name").Pluck("name", &groups).Error
	if err != nil {
		return nil, err
	}
	return &NodeImpact{Ports: nonNil(ports), Groups: nonNil(groups)}, nil
}

// DeleteNodes 删除节点，返回被一起删除的端口
func (s *Service) DeleteNodes(ids []uint) ([]PortRef, error) {
	ports, err := s.portsOf(store.TargetNode, ids)
	if err != nil {
		return nil, err
	}
	if err := s.db.Transaction(func(tx *gorm.DB) error { return deleteNodesTx(tx, ids) }); err != nil {
		return nil, err
	}
	s.changed()
	return nonNil(ports), nil
}

// 批量操作
const (
	BatchDelete          = "delete"
	BatchEnable          = "enable"
	BatchDisable         = "disable"
	BatchAddTags         = "add_tags"
	BatchRemoveTags      = "remove_tags"
	BatchAddToGroup      = "add_to_group"
	BatchRemoveFromGroup = "remove_from_group"
)

type NodeBatch struct {
	IDs        []uint   `json:"ids"`
	Action     string   `json:"action"`
	TagIDs     []uint   `json:"tag_ids"`
	TagNames   []string `json:"tag_names"`
	GroupID    uint     `json:"group_id"`
	GroupIDs   []uint   `json:"group_ids"`
	GroupNames []string `json:"group_names"`
}

func (s *Service) BatchNodes(b NodeBatch) error {
	b.IDs = uniq(b.IDs)
	if len(b.IDs) == 0 {
		return errInvalid("未选择节点")
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		switch b.Action {
		case BatchDelete:
			return deleteNodesTx(tx, b.IDs)
		case BatchEnable, BatchDisable:
			return tx.Model(&store.Node{}).Where("id IN ?", b.IDs).Update("enabled", b.Action == BatchEnable).Error
		case BatchAddTags:
			if err := validateMemberNodes(tx, b.IDs); err != nil {
				return err
			}
			tags, err := ensureTagsTx(tx, b.TagIDs, b.TagNames)
			if err != nil {
				return err
			}
			return addTagsTx(tx, b.IDs, tags)
		case BatchRemoveTags:
			return tx.Where("node_id IN ? AND tag_id IN ?", b.IDs, b.TagIDs).Delete(&store.NodeTag{}).Error
		case BatchAddToGroup:
			return addNodesToGroupsTx(tx, b.IDs, append(b.GroupIDs, b.GroupID), b.GroupNames)
		case BatchRemoveFromGroup:
			return tx.Where("group_id = ? AND node_id IN ?", b.GroupID, b.IDs).Delete(&store.GroupMember{}).Error
		default:
			return errInvalid("未知的批量操作: %s", b.Action)
		}
	})
	if err != nil {
		return err
	}
	s.changed()
	return nil
}

// 导出格式
const (
	ExportURI    = "uri"
	ExportBase64 = "base64"
	ExportClash  = "clash"
)

func (s *Service) ExportNodes(ids []uint, format string) (string, error) {
	var nodes []store.Node
	if err := s.db.Where("id IN ?", ids).Order("sort, id").Find(&nodes).Error; err != nil {
		return "", err
	}
	proxies := make([]*parser.Proxy, len(nodes))
	for i := range nodes {
		proxies[i] = ToProxy(&nodes[i])
	}

	switch format {
	case ExportURI, "":
		lines := make([]string, 0, len(proxies))
		for _, p := range proxies {
			u, err := parser.ShareURI(p)
			if err != nil {
				return "", errInvalid("%s: %s", p.Name, err.Error())
			}
			lines = append(lines, u)
		}
		return strings.Join(lines, "\n"), nil
	case ExportBase64:
		return parser.ToBase64Subscription(proxies)
	case ExportClash:
		return parser.ToClashYAML(proxies)
	default:
		return "", errInvalid("未知的导出格式: %s", format)
	}
}

// NodeShareURI 返回节点的分享链接；original 表示是否为导入时的原始链接
func (s *Service) NodeShareURI(id uint) (uri string, original bool, err error) {
	n, err := s.getNode(id)
	if err != nil {
		return "", false, err
	}
	uri, err = parser.ShareURI(ToProxy(n))
	return uri, n.RawURI != "", err
}

func uniq(ids []uint) []uint {
	seen := make(map[uint]bool, len(ids))
	out := make([]uint, 0, len(ids))
	for _, id := range ids {
		if id != 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
