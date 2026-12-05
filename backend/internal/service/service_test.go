package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"berthport/internal/config"
	"berthport/internal/parser"
	"berthport/internal/store"
)

func newTestService(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(&config.Config{DataDir: dir, DBType: config.DBSQLite, DBDSN: dir + "/test.db"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			sqlDB.Close()
		}
	})
	return New(db)
}

func mustOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func errKind(err error) int {
	var se *Error
	if errors.As(err, &se) {
		return se.Kind
	}
	return 0
}

func importLinks(t *testing.T, s *Service, links ...string) *ImportResult {
	t.Helper()
	preview, err := s.ParseImport([]byte(strings.Join(links, "\n")))
	mustOK(t, err)
	var proxies []*parser.Proxy
	for _, it := range preview.Items {
		if it.Proxy != nil {
			proxies = append(proxies, it.Proxy)
		}
	}
	res, err := s.CommitImport(ImportCommit{Proxies: proxies})
	mustOK(t, err)
	return res
}

func nodeByName(t *testing.T, s *Service, name string) store.Node {
	t.Helper()
	var n store.Node
	mustOK(t, s.db.Where("name = ?", name).First(&n).Error)
	return n
}

func memberNames(t *testing.T, s *Service, groupID uint) []string {
	t.Helper()
	members, err := s.GroupMembers(groupID)
	mustOK(t, err)
	names := make([]string, len(members))
	for i, m := range members {
		names[i] = m.Name
	}
	return names
}

// ---------- 导入 ----------

func TestImportPreviewAndCommit(t *testing.T) {
	s := newTestService(t)
	importLinks(t, s, "trojan://pw@a.com:443#A")

	preview, err := s.ParseImport([]byte(strings.Join([]string{
		"trojan://pw@a.com:443#A-改名", // 与已有节点重复
		"trojan://pw@b.com:443#B",
		"trojan://pw@b.com:443#B2", // 与本批次重复
		"bad-line://x",
	}, "\n")))
	mustOK(t, err)
	if preview.Valid != 3 || preview.Failed != 1 || preview.Dups != 2 {
		t.Fatalf("preview valid=%d failed=%d dups=%d", preview.Valid, preview.Failed, preview.Dups)
	}
	if preview.Items[0].DuplicateOf == nil || preview.Items[0].DuplicateOf.Name != "A" {
		t.Errorf("item0 should duplicate A: %+v", preview.Items[0])
	}
	if !preview.Items[2].DupInBatch {
		t.Errorf("item2 should be dup in batch")
	}

	tag, err := s.CreateTag(TagInput{Name: "导入"})
	mustOK(t, err)
	group, err := s.CreateGroup(GroupInput{Name: "G", Strategy: store.StrategySelect})
	mustOK(t, err)

	var proxies []*parser.Proxy
	for _, it := range preview.Items {
		if it.Proxy != nil {
			proxies = append(proxies, it.Proxy)
		}
	}
	res, err := s.CommitImport(ImportCommit{Proxies: proxies, TagIDs: []uint{tag.ID}, GroupID: group.ID, OnDuplicate: OnDupOverwrite})
	mustOK(t, err)
	if res.Added != 1 || res.Updated != 1 || res.Skipped != 1 {
		t.Fatalf("result = %+v", res)
	}

	a := nodeByName(t, s, "A-改名")
	if a.OriginalName != "A-改名" {
		t.Errorf("overwrite should update original_name, got %q", a.OriginalName)
	}
	if got := memberNames(t, s, group.ID); len(got) != 2 {
		t.Errorf("group members = %v", got)
	}
	tags, err := s.ListTags()
	mustOK(t, err)
	if tags[0].NodeCount != 2 {
		t.Errorf("tag node_count = %d", tags[0].NodeCount)
	}
}

// ---------- 分组：按标签自动收集 ----------

func TestGroupAutoRuleFollowsTags(t *testing.T) {
	s := newTestService(t)
	importLinks(t, s,
		"trojan://pw@hk1.com:443#香港 01",
		"trojan://pw@hk2.com:443#香港 02",
		"trojan://pw@jp1.com:443#日本 01",
	)
	hk, _ := s.CreateTag(TagInput{Name: "香港"})
	fast, _ := s.CreateTag(TagInput{Name: "高速"})
	hk1, hk2, jp1 := nodeByName(t, s, "香港 01"), nodeByName(t, s, "香港 02"), nodeByName(t, s, "日本 01")

	group, err := s.CreateGroup(GroupInput{
		Name: "香港组", Strategy: store.StrategyURLTest,
		AutoRule: &store.GroupAutoRule{TagIDs: []uint{hk.ID}},
	})
	mustOK(t, err)
	if got := memberNames(t, s, group.ID); len(got) != 0 {
		t.Fatalf("no tagged nodes yet, got %v", got)
	}

	// 打标签后自动成为成员
	mustOK(t, s.BatchNodes(NodeBatch{IDs: []uint{hk1.ID, hk2.ID}, Action: BatchAddTags, TagIDs: []uint{hk.ID}}))
	if got := memberNames(t, s, group.ID); strings.Join(got, ",") != "香港 01,香港 02" {
		t.Fatalf("after tagging: %v", got)
	}

	// 去掉标签后自动移出
	mustOK(t, s.BatchNodes(NodeBatch{IDs: []uint{hk2.ID}, Action: BatchRemoveTags, TagIDs: []uint{hk.ID}}))
	if got := memberNames(t, s, group.ID); strings.Join(got, ",") != "香港 01" {
		t.Fatalf("after untagging: %v", got)
	}

	// 禁用的节点不计入
	mustOK(t, s.BatchNodes(NodeBatch{IDs: []uint{hk1.ID}, Action: BatchDisable}))
	if got := memberNames(t, s, group.ID); len(got) != 0 {
		t.Fatalf("disabled node should be excluded: %v", got)
	}
	mustOK(t, s.BatchNodes(NodeBatch{IDs: []uint{hk1.ID}, Action: BatchEnable}))

	// all：必须同时带两个标签
	mustOK(t, s.BatchNodes(NodeBatch{IDs: []uint{hk1.ID, jp1.ID}, Action: BatchAddTags, TagIDs: []uint{fast.ID}}))
	_, err = s.UpdateGroup(group.ID, GroupInput{
		Name: "香港组", Strategy: store.StrategyURLTest,
		AutoRule: &store.GroupAutoRule{Match: "all", TagIDs: []uint{hk.ID}, NameRegex: "01$"},
	})
	mustOK(t, err)
	if got := memberNames(t, s, group.ID); strings.Join(got, ",") != "香港 01" {
		t.Fatalf("match all: %v", got)
	}

	// 手动成员排在前面，且与自动成员去重
	mustOK(t, s.SetGroupMembers(group.ID, []uint{jp1.ID, hk1.ID}))
	members, err := s.GroupMembers(group.ID)
	mustOK(t, err)
	if len(members) != 2 || members[0].Name != "日本 01" || members[1].Source != MemberManual {
		t.Fatalf("manual + auto: %+v", members)
	}
}

func TestBatchNodeMemberships(t *testing.T) {
	s := newTestService(t)
	importLinks(t, s, "http://a.example:8080#A", "http://b.example:8080#B")
	a, b := nodeByName(t, s, "A"), nodeByName(t, s, "B")
	ids := []uint{a.ID, b.ID}
	tag, err := s.CreateTag(TagInput{Name: "已有标签"})
	mustOK(t, err)
	manual, err := s.CreateGroup(GroupInput{Name: "已有分组", Strategy: store.StrategySelect, AutoRule: &store.GroupAutoRule{NameRegex: "^A$"}})
	mustOK(t, err)
	auto, err := s.CreateGroup(GroupInput{Name: "规则分组", Strategy: store.StrategySelect, AutoRule: &store.GroupAutoRule{TagIDs: []uint{tag.ID}}})
	mustOK(t, err)
	for range 2 { // 重复提交时复用已有名称和关系
		mustOK(t, s.BatchNodes(NodeBatch{IDs: ids, Action: BatchAddTags, TagIDs: []uint{tag.ID}, TagNames: []string{"新标签", "已有标签"}}))
		mustOK(t, s.BatchNodes(NodeBatch{IDs: ids, Action: BatchAddToGroup, GroupID: manual.ID, GroupIDs: []uint{manual.ID}, GroupNames: []string{"新分组", "已有分组"}}))
	}
	if err := s.BatchNodes(NodeBatch{IDs: ids, Action: BatchAddToGroup, GroupIDs: []uint{9999}, GroupNames: []string{"应回滚"}}); err == nil {
		t.Fatal("accepted missing group")
	}
	if err := s.BatchNodes(NodeBatch{IDs: ids, Action: BatchAddTags, TagIDs: []uint{9999}, TagNames: []string{"应回滚"}}); err == nil {
		t.Fatal("accepted missing tag")
	}
	groups, err := s.ListGroups()
	mustOK(t, err)
	if len(groups) != 3 || tagCount(t, s) != 2 {
		t.Fatal("unexpected groups or tags after retry and rollback")
	}
	page, err := s.ListNodes(NodeQuery{})
	mustOK(t, err)
	if len(page.Items) != 2 {
		t.Fatalf("node count = %d", len(page.Items))
	}
	for _, n := range page.Items {
		if len(n.Tags) != 2 || len(n.Groups) != 3 || n.Groups[0].ID != manual.ID || n.Groups[0].Source != MemberManual || n.Groups[1].ID != auto.ID || n.Groups[1].Source != MemberAuto || n.Groups[2].Name != "新分组" {
			t.Fatalf("unexpected memberships: tags=%v groups=%v", n.Tags, n.Groups)
		}
	}
	mustOK(t, s.BatchNodes(NodeBatch{IDs: []uint{a.ID}, Action: BatchDisable}))
	view, err := s.GetNode(a.ID, false)
	mustOK(t, err)
	if len(view.Groups) != 2 || view.Groups[0].Source != MemberManual || view.Groups[1].Source != MemberManual {
		t.Fatalf("disabled membership = %v", view.Groups)
	}
}

func TestGroupRegexMatchesOriginalName(t *testing.T) {
	s := newTestService(t)
	importLinks(t, s, "trojan://pw@hk.com:443#HK-IPLC")
	n := nodeByName(t, s, "HK-IPLC")
	_, err := s.UpdateNode(n.ID, NodeInput{Name: "我的节点", Protocol: n.Protocol, Server: n.Server, Port: n.Port, Config: decodeConfig(&n)})
	mustOK(t, err)

	g, err := s.CreateGroup(GroupInput{Name: "HK", Strategy: store.StrategySelect, AutoRule: &store.GroupAutoRule{NameRegex: "(?i)^hk"}})
	mustOK(t, err)
	if got := memberNames(t, s, g.ID); strings.Join(got, ",") != "我的节点" {
		t.Fatalf("regex should match original_name: %v", got)
	}

	if _, err := s.CreateGroup(GroupInput{Name: "bad", Strategy: store.StrategySelect, AutoRule: &store.GroupAutoRule{NameRegex: "("}}); errKind(err) != KindInvalid {
		t.Errorf("invalid regex should fail, got %v", err)
	}
	if _, err := s.CreateGroup(GroupInput{Name: "bad", Strategy: "random"}); errKind(err) != KindInvalid {
		t.Errorf("invalid strategy should fail, got %v", err)
	}
}

func TestSelectGroupNode(t *testing.T) {
	s := newTestService(t)
	importLinks(t, s, "trojan://pw@a.com:443#A", "trojan://pw@b.com:443#B")
	a, b := nodeByName(t, s, "A"), nodeByName(t, s, "B")
	g, _ := s.CreateGroup(GroupInput{Name: "G", Strategy: store.StrategySelect, NodeIDs: []uint{a.ID}})

	if err := s.SelectGroupNode(g.ID, b.ID); errKind(err) != KindInvalid {
		t.Errorf("non-member should be rejected, got %v", err)
	}
	mustOK(t, s.SelectGroupNode(g.ID, a.ID))
	view, _ := s.GetGroup(g.ID)
	if view.SelectedName != "A" {
		t.Errorf("selected = %q", view.SelectedName)
	}

	// 删除选中的节点后 selected_node_id 置空
	_, err := s.DeleteNodes([]uint{a.ID})
	mustOK(t, err)
	view, _ = s.GetGroup(g.ID)
	if view.SelectedNodeID != nil {
		t.Errorf("selected_node_id should be cleared")
	}
}

// ---------- 删除级联 ----------

func TestDeleteNodeCascade(t *testing.T) {
	s := newTestService(t)
	importLinks(t, s, "trojan://pw@a.com:443#A")
	a := nodeByName(t, s, "A")
	tag, _ := s.CreateTag(TagInput{Name: "T"})
	mustOK(t, s.BatchNodes(NodeBatch{IDs: []uint{a.ID}, Action: BatchAddTags, TagIDs: []uint{tag.ID}}))
	g, _ := s.CreateGroup(GroupInput{Name: "G", Strategy: store.StrategySelect, NodeIDs: []uint{a.ID}})
	mustOK(t, s.db.Create(&store.PortBinding{Port: 20001, TargetType: store.TargetNode, TargetID: a.ID, Enabled: true}).Error)
	mustOK(t, s.db.Create(&store.PortBinding{Port: 20002, TargetType: store.TargetGroup, TargetID: g.ID, Enabled: true}).Error)

	impact, err := s.NodeImpact([]uint{a.ID})
	mustOK(t, err)
	if len(impact.Ports) != 1 || impact.Ports[0].Port != 20001 || len(impact.Groups) != 1 {
		t.Fatalf("impact = %+v", impact)
	}

	ports, err := s.DeleteNodes([]uint{a.ID})
	mustOK(t, err)
	if len(ports) != 1 {
		t.Fatalf("deleted ports = %+v", ports)
	}
	for _, m := range []any{&store.NodeTag{}, &store.GroupMember{}} {
		var count int64
		s.db.Model(m).Count(&count)
		if count != 0 {
			t.Errorf("%T rows left: %d", m, count)
		}
	}
	var portCount int64
	s.db.Model(&store.PortBinding{}).Count(&portCount)
	if portCount != 1 {
		t.Errorf("group port should remain, got %d ports", portCount)
	}

	ports, err = s.DeleteGroup(g.ID)
	mustOK(t, err)
	if len(ports) != 1 || ports[0].Port != 20002 {
		t.Errorf("group deleted ports = %+v", ports)
	}
}

func TestDeleteTagCleansRulesAndSubscription(t *testing.T) {
	s := newTestService(t)
	t1, _ := s.CreateTag(TagInput{Name: "T1"})
	t2, _ := s.CreateTag(TagInput{Name: "T2"})
	g, err := s.CreateGroup(GroupInput{Name: "G", Strategy: store.StrategySelect, AutoRule: &store.GroupAutoRule{TagIDs: []uint{t1.ID, t2.ID}}})
	mustOK(t, err)
	sub := store.Subscription{Name: "S", URL: "http://x", TagID: &t1.ID, Enabled: true}
	mustOK(t, s.db.Create(&sub).Error)

	mustOK(t, s.DeleteTag(t1.ID))

	view, _ := s.GetGroup(g.ID)
	if len(view.AutoRule.TagIDs) != 1 || view.AutoRule.TagIDs[0] != t2.ID {
		t.Errorf("rule tag_ids = %v", view.AutoRule.TagIDs)
	}
	got, _ := s.getSubscription(sub.ID)
	if got.TagID != nil {
		t.Errorf("subscription tag_id should be cleared")
	}
}

// ---------- 节点编辑 ----------

func TestUpdateNodeMaskedPasswordAndConflict(t *testing.T) {
	s := newTestService(t)
	importLinks(t, s, "trojan://secret@a.com:443#A", "trojan://pw@b.com:443#B")
	a := nodeByName(t, s, "A")

	view, err := s.GetNode(a.ID, false)
	mustOK(t, err)
	if view.Config["password"] != MaskValue {
		t.Fatalf("password should be masked: %v", view.Config)
	}

	// 原样提交打码值 = 保持原密码
	_, err = s.UpdateNode(a.ID, NodeInput{Name: "A2", Protocol: a.Protocol, Server: a.Server, Port: a.Port, Config: view.Config})
	mustOK(t, err)
	revealed, _ := s.GetNode(a.ID, true)
	if revealed.Config["password"] != "secret" || revealed.Name != "A2" || revealed.OriginalName != "A" {
		t.Fatalf("after update: name=%s original=%s config=%v", revealed.Name, revealed.OriginalName, revealed.Config)
	}

	// 改成与 B 相同的连接参数 → 冲突
	_, err = s.UpdateNode(a.ID, NodeInput{Name: "A", Protocol: "trojan", Server: "b.com", Port: 443, Config: map[string]any{"password": "pw"}})
	if errKind(err) != KindConflict {
		t.Fatalf("want conflict, got %v", err)
	}
}

func TestListNodesFilters(t *testing.T) {
	s := newTestService(t)
	importLinks(t, s, "trojan://pw@hk.com:443#香港 A", "ss://"+b64url("aes-128-gcm:p")+"@jp.com:8388#日本 B", "socks5://c.com:1080#C")
	tag, _ := s.CreateTag(TagInput{Name: "T"})
	c := nodeByName(t, s, "C")
	mustOK(t, s.BatchNodes(NodeBatch{IDs: []uint{c.ID}, Action: BatchAddTags, TagIDs: []uint{tag.ID}}))

	cases := []struct {
		q    NodeQuery
		want int64
	}{
		{NodeQuery{}, 3},
		{NodeQuery{Keyword: "香港"}, 1},
		{NodeQuery{Keyword: "JP.COM"}, 1},
		{NodeQuery{Protocol: "ss"}, 1},
		{NodeQuery{TagID: tag.ID}, 1},
		{NodeQuery{PageQuery: PageQuery{Page: 2, Size: 2}}, 3},
	}
	for _, tc := range cases {
		page, err := s.ListNodes(tc.q)
		mustOK(t, err)
		if page.Total != tc.want {
			t.Errorf("%+v: total = %d, want %d", tc.q, page.Total, tc.want)
		}
	}
	page, _ := s.ListNodes(NodeQuery{PageQuery: PageQuery{Page: 2, Size: 2}})
	if len(page.Items) != 1 {
		t.Errorf("page 2 items = %d", len(page.Items))
	}
}

// ---------- 订阅 ----------

type fakeSub struct {
	mu   sync.Mutex
	body string
	ua   atomic.Value
}

func (f *fakeSub) set(lines ...string) {
	f.mu.Lock()
	f.body = b64(strings.Join(lines, "\n"))
	f.mu.Unlock()
}

func (f *fakeSub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.ua.Store(r.UserAgent())
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("subscription-userinfo", "upload=100; download=200; total=1000; expire=1893456000")
	w.Write([]byte(f.body))
}

func TestSubscriptionRefreshLifecycle(t *testing.T) {
	s := newTestService(t)
	fake := &fakeSub{}
	srv := httptest.NewServer(fake)
	defer srv.Close()

	// 已有一个手动导入的节点 X，订阅里也会出现
	importLinks(t, s, "trojan://pw@x.com:443#X")

	changes := 0
	s.OnChange(func() { changes++ })

	fake.set("trojan://pw@a.com:443#A", "trojan://pw@b.com:443#B", "trojan://pw@c.com:443#C", "trojan://pw@x.com:443#X-sub")
	sub, res, err := s.CreateSubscription(context.Background(), SubscriptionInput{Name: "机场A", URL: srv.URL})
	mustOK(t, err)
	if res == nil || res.Added != 3 || res.Duplicated != 1 {
		t.Fatalf("first refresh = %+v, last_error=%q", res, sub.LastError)
	}
	if fake.ua.Load() != "clash.meta" {
		t.Errorf("default UA = %v", fake.ua.Load())
	}
	if sub.TagID == nil || sub.TotalBytes == nil || *sub.TotalBytes != 1000 || sub.ExpireAt == nil || sub.LastUpdatedAt == nil {
		t.Fatalf("subscription after refresh = %+v", sub)
	}
	if changes == 0 {
		t.Errorf("OnChange should be called")
	}

	// 用户改了 A 的名字，去掉了 B 的自动标签
	a, b := nodeByName(t, s, "A"), nodeByName(t, s, "B")
	_, err = s.UpdateNode(a.ID, NodeInput{Name: "我的A", Protocol: a.Protocol, Server: a.Server, Port: a.Port, Config: decodeConfig(&a)})
	mustOK(t, err)
	mustOK(t, s.BatchNodes(NodeBatch{IDs: []uint{b.ID}, Action: BatchRemoveTags, TagIDs: []uint{*sub.TagID}}))

	// 上游：A、B 改名，C 消失，新增 D
	fake.set("trojan://pw@a.com:443#A-new", "trojan://pw@b.com:443#B-new", "trojan://pw@d.com:443#D")
	res, err = s.RefreshSubscription(context.Background(), sub.ID)
	mustOK(t, err)
	if res.Added != 1 || res.Updated != 2 || res.Stale != 1 {
		t.Fatalf("second refresh = %+v", res)
	}

	a2, _ := s.GetNode(a.ID, false)
	if a2.Name != "我的A" || a2.OriginalName != "A-new" {
		t.Errorf("renamed node: name=%q original=%q", a2.Name, a2.OriginalName)
	}
	b2, _ := s.GetNode(b.ID, false)
	if b2.Name != "B-new" || len(b2.Tags) != 0 {
		t.Errorf("B: name=%q tags=%v (auto tag must not be re-added)", b2.Name, b2.Tags)
	}
	d := nodeByName(t, s, "D")
	dv, _ := s.GetNode(d.ID, false)
	if len(dv.Tags) != 1 || dv.Tags[0].Name != "机场A" {
		t.Errorf("new node D should get auto tag: %v", dv.Tags)
	}
	c := nodeByName(t, s, "C")
	if c.Status != store.NodeStatusStale {
		t.Errorf("C should be stale, got %s", c.Status)
	}

	// 失效节点不进入分组
	g, _ := s.CreateGroup(GroupInput{Name: "G", Strategy: store.StrategySelect, AutoRule: &store.GroupAutoRule{SubscriptionIDs: []uint{sub.ID}}})
	names := memberNames(t, s, g.ID)
	sort.Strings(names)
	if strings.Join(names, ",") != "B-new,D,我的A" {
		t.Errorf("subscription group members = %v", names)
	}

	// C 重新出现时恢复为正常
	fake.set("trojan://pw@a.com:443#A-new", "trojan://pw@c.com:443#C")
	res, err = s.RefreshSubscription(context.Background(), sub.ID)
	mustOK(t, err)
	if c = nodeByName(t, s, "C"); c.Status != store.NodeStatusActive {
		t.Errorf("C should be active again")
	}

	// 空内容：报错，不标记失效
	fake.set("# nothing")
	if _, err := s.RefreshSubscription(context.Background(), sub.ID); err == nil {
		t.Fatal("empty subscription should fail")
	}
	got, _ := s.getSubscription(sub.ID)
	if got.LastError == "" {
		t.Errorf("last_error should be recorded")
	}
	if a3, _ := s.GetNode(a.ID, false); a3.Status != store.NodeStatusActive {
		t.Errorf("nodes must not be marked stale on failed refresh")
	}

	// 清理失效节点
	n, err := s.CleanStale(sub.ID)
	mustOK(t, err)
	if n != 2 { // B-new、D
		t.Errorf("cleaned = %d", n)
	}

	// 删除订阅但保留节点
	mustOK(t, s.DeleteSubscription(sub.ID, false))
	a4, _ := s.GetNode(a.ID, false)
	if a4.SubscriptionID != nil || a4.Source != store.SourceImport {
		t.Errorf("kept node: sub=%v source=%s", a4.SubscriptionID, a4.Source)
	}
}

func TestSubscriptionValidation(t *testing.T) {
	s := newTestService(t)
	for _, u := range []string{"", "ftp://a.com/sub", "not a url"} {
		if _, _, err := s.CreateSubscription(context.Background(), SubscriptionInput{Name: "S", URL: u}); errKind(err) != KindInvalid {
			t.Errorf("url %q: want invalid, got %v", u, err)
		}
	}
}

func TestParseSubInfo(t *testing.T) {
	info := parseSubInfo("upload=1; download=2; total=3; expire=0")
	if *info.upload != 1 || *info.download != 2 || *info.total != 3 || info.expire != nil {
		t.Errorf("info = %+v", info)
	}
	if parseSubInfo("") != nil {
		t.Error("empty header should return nil")
	}
}

// ---------- 设置 ----------

func TestSettings(t *testing.T) {
	s := newTestService(t)
	all, err := s.Settings()
	mustOK(t, err)
	if all[SetCoreKind] != "mihomo" {
		t.Errorf("default core.kind = %v", all[SetCoreKind])
	}

	mustOK(t, s.UpdateSettings(map[string]any{SetSubDefaultUA: "v2rayN", SetSubDefaultMinutes: 60}))
	mustOK(t, s.UpdateSettings(map[string]any{SetSubDefaultUA: "mihomo"})) // 覆盖已有值
	if s.settingString(SetSubDefaultUA) != "mihomo" || s.settingInt(SetSubDefaultMinutes) != 60 {
		t.Errorf("ua=%s minutes=%d", s.settingString(SetSubDefaultUA), s.settingInt(SetSubDefaultMinutes))
	}

	if err := s.UpdateSettings(map[string]any{"admin.password_hash": "x"}); errKind(err) != KindInvalid {
		t.Errorf("unknown key should be rejected, got %v", err)
	}
}
