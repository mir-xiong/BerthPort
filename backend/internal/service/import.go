package service

import (
	"gorm.io/gorm"

	"berthport/internal/parser"
	"berthport/internal/store"
)

// 导入的上限，防止一次性提交过大内容
const maxImportItems = 10000

type DuplicateRef struct {
	ID   uint   `json:"id"`
	Name string `json:"name"`
}

// PreviewItem 导入预览中的一条
type PreviewItem struct {
	Index       int           `json:"index"`
	Raw         string        `json:"raw"`
	Proxy       *parser.Proxy `json:"proxy,omitempty"`
	Error       string        `json:"error,omitempty"`
	Fingerprint string        `json:"fingerprint,omitempty"`
	DuplicateOf *DuplicateRef `json:"duplicate_of,omitempty"` // 与已有节点重复
	DupInBatch  bool          `json:"dup_in_batch,omitempty"` // 与本次导入中前面的条目重复
}

type ImportPreview struct {
	Format string        `json:"format"`
	Items  []PreviewItem `json:"items"`
	Valid  int           `json:"valid"`
	Failed int           `json:"failed"`
	Dups   int           `json:"duplicates"`
}

// ParseImport 只解析、不保存
func (s *Service) ParseImport(content []byte) (*ImportPreview, error) {
	res, err := parser.ParseContent(content)
	if err != nil {
		return nil, errParse("%s", err.Error())
	}
	if len(res.Items) > maxImportItems {
		return nil, errInvalid("一次最多导入 %d 条", maxImportItems)
	}

	fps := make([]string, 0, len(res.Items))
	for _, it := range res.Items {
		if it.Proxy != nil {
			fps = append(fps, parser.Fingerprint(it.Proxy))
		}
	}
	existing, err := nodesByFingerprint(s.db, fps)
	if err != nil {
		return nil, err
	}

	out := &ImportPreview{Format: res.Format, Items: make([]PreviewItem, len(res.Items))}
	seen := map[string]bool{}
	for i, it := range res.Items {
		pi := PreviewItem{Index: i, Raw: it.Raw, Proxy: it.Proxy, Error: it.Err}
		if it.Proxy == nil {
			out.Failed++
		} else {
			out.Valid++
			pi.Fingerprint = parser.Fingerprint(it.Proxy)
			if n, ok := existing[pi.Fingerprint]; ok {
				pi.DuplicateOf = &DuplicateRef{ID: n.ID, Name: n.Name}
				out.Dups++
			} else if seen[pi.Fingerprint] {
				pi.DupInBatch = true
				out.Dups++
			}
			seen[pi.Fingerprint] = true
		}
		out.Items[i] = pi
	}
	return out, nil
}

func nodesByFingerprint(db *gorm.DB, fps []string) (map[string]store.Node, error) {
	out := make(map[string]store.Node, len(fps))
	// 分批查询，避免 IN 参数过多（SQLite 默认上限 32766）
	for start := 0; start < len(fps); start += 500 {
		end := min(start+500, len(fps))
		var nodes []store.Node
		if err := db.Where("fingerprint IN ?", fps[start:end]).Find(&nodes).Error; err != nil {
			return nil, err
		}
		for _, n := range nodes {
			out[n.Fingerprint] = n
		}
	}
	return out, nil
}

// 遇到重复节点时的处理方式
const (
	OnDupSkip      = "skip"
	OnDupOverwrite = "overwrite"
)

type ImportCommit struct {
	Proxies     []*parser.Proxy `json:"proxies"`
	TagIDs      []uint          `json:"tag_ids"`
	TagNames    []string        `json:"tag_names"` // 不存在的标签在导入时创建
	GroupID     uint            `json:"group_id"`
	OnDuplicate string          `json:"on_duplicate"`
}

type ImportFailure struct {
	Name  string `json:"name"`
	Error string `json:"error"`
}

type ImportResult struct {
	Added   int             `json:"added"`
	Updated int             `json:"updated"`
	Skipped int             `json:"skipped"`
	Failed  []ImportFailure `json:"failed"`
}

// CommitImport 保存预览确认后的节点。服务端重新校验并计算指纹，不信任客户端提交的结果
func (s *Service) CommitImport(in ImportCommit) (*ImportResult, error) {
	if len(in.Proxies) == 0 {
		return nil, errInvalid("没有要导入的节点")
	}
	if len(in.Proxies) > maxImportItems {
		return nil, errInvalid("一次最多导入 %d 条", maxImportItems)
	}
	if in.OnDuplicate == "" {
		in.OnDuplicate = OnDupSkip
	}
	if in.OnDuplicate != OnDupSkip && in.OnDuplicate != OnDupOverwrite {
		return nil, errInvalid("未知的重复处理方式: %s", in.OnDuplicate)
	}

	res := &ImportResult{Failed: []ImportFailure{}}
	valid := make([]*parser.Proxy, 0, len(in.Proxies))
	fps := make([]string, 0, len(in.Proxies))
	for _, p := range in.Proxies {
		if p == nil {
			continue
		}
		if p.Config == nil {
			p.Config = map[string]any{}
		}
		if err := p.Validate(); err != nil {
			res.Failed = append(res.Failed, ImportFailure{Name: p.Name, Error: err.Error()})
			continue
		}
		valid = append(valid, p)
		fps = append(fps, parser.Fingerprint(p))
	}

	err := s.db.Transaction(func(tx *gorm.DB) error {
		existing, err := nodesByFingerprint(tx, fps)
		if err != nil {
			return err
		}
		var touched []uint
		seen := map[string]bool{}
		for i, p := range valid {
			fp := fps[i]
			if seen[fp] {
				res.Skipped++
				continue
			}
			seen[fp] = true

			if n, ok := existing[fp]; ok {
				if in.OnDuplicate == OnDupSkip {
					res.Skipped++
					continue
				}
				cols := map[string]any{"name": p.Name, "original_name": p.Name, "config": encodeConfig(p.Config)}
				if raw := parser.VerifiedRaw(p); raw != "" {
					cols["raw_uri"] = raw
				}
				err := tx.Model(&store.Node{}).Where("id = ?", n.ID).Updates(cols).Error
				if err != nil {
					return err
				}
				res.Updated++
				touched = append(touched, n.ID)
				continue
			}

			n := store.Node{
				Name: p.Name, OriginalName: p.Name, Protocol: p.Protocol, Server: p.Server, Port: p.Port,
				Config: encodeConfig(p.Config), Fingerprint: fp, RawURI: parser.VerifiedRaw(p), Source: store.SourceImport,
				Status: store.NodeStatusActive, Enabled: true,
			}
			if err := tx.Create(&n).Error; err != nil {
				return err
			}
			res.Added++
			touched = append(touched, n.ID)
		}

		tagIDs, err := ensureTagsTx(tx, in.TagIDs, in.TagNames)
		if err != nil {
			return err
		}
		if err := addTagsTx(tx, touched, tagIDs); err != nil {
			return err
		}
		if in.GroupID > 0 {
			return addGroupMembersTx(tx, in.GroupID, touched)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if res.Added+res.Updated > 0 {
		s.changed()
	}
	return res, nil
}
