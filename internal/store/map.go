package store

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
)

const (
	maxMapPositions  = 1000
	maxMapCoordinate = 1e6
)

// mapNodeRE 限定可保存位置的节点：主机资产或代码平台（以域名标识）。
var mapNodeRE = regexp.MustCompile(`^(host|forge)/[a-z0-9][a-z0-9._:-]{0,127}$`)

// mapSpecFields 是地图需要的 spec 字段；其余内容（如 runbook_md）体积大且用不到，不随地图返回。
var mapSpecFields = map[AssetKind][]string{
	KindHost:    {"kind", "platform", "status", "code_platform", "parent_host"},
	KindProject: {"level", "purpose", "language", "repository", "repositories", "host", "runtime", "deploy", "code_path", "instances", "relations", "credential_refs"},
	KindPointer: {"host", "instances", "relations", "credential_refs"},
	// 凭据只返回存放位置与用途，不得加入任何保密字段
	KindCredential: {"host", "instances", "target_host"},
}

// MapAsset 是地图中的一项资产，Spec 只含 mapSpecFields 列出的字段。
type MapAsset struct {
	Slug    string                     `json:"slug"`
	Title   string                     `json:"title"`
	Summary string                     `json:"summary"`
	Tags    []string                   `json:"tags"`
	Spec    map[string]json.RawMessage `json:"spec"`
}

// MapPosition 是节点左上角在画布中的坐标。
type MapPosition struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// AssetMap 汇总绘制资产地图所需的全部数据，不含已归档与已删除资产。
type AssetMap struct {
	Hosts       []MapAsset             `json:"hosts"`
	Projects    []MapAsset             `json:"projects"`
	Pointers    []MapAsset             `json:"pointers"`
	Credentials []MapAsset             `json:"credentials"`
	Positions   map[string]MapPosition `json:"positions"`
}

func (s *Store) AdminAssetMap(ctx context.Context) (AssetMap, error) {
	out := AssetMap{Hosts: []MapAsset{}, Projects: []MapAsset{}, Pointers: []MapAsset{}, Credentials: []MapAsset{}, Positions: map[string]MapPosition{}}
	lists := map[string]*[]MapAsset{
		string(KindHost): &out.Hosts, string(KindProject): &out.Projects,
		string(KindPointer): &out.Pointers, string(KindCredential): &out.Credentials,
	}
	assets, err := s.queryAssetsRaw(ctx, AssetFilter{Kinds: slices.Collect(maps.Keys(lists))})
	if err != nil {
		return out, err
	}
	for _, a := range assets {
		var spec map[string]json.RawMessage
		if err := json.Unmarshal(a.Spec, &spec); err != nil {
			return out, fmt.Errorf("解析 %s/%s 的 spec 失败: %w", a.Kind, a.Slug, err)
		}
		item := MapAsset{Slug: a.Slug, Title: a.Title, Summary: a.Summary, Tags: a.Tags, Spec: map[string]json.RawMessage{}}
		for _, key := range mapSpecFields[AssetKind(a.Kind)] {
			if v, ok := spec[key]; ok {
				item.Spec[key] = v
			}
		}
		list := lists[a.Kind]
		*list = append(*list, item)
	}

	rows, err := s.readDB.QueryContext(ctx, `SELECT node, x, y FROM map_positions`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var node string
		var p MapPosition
		if err := rows.Scan(&node, &p.X, &p.Y); err != nil {
			return out, err
		}
		out.Positions[node] = p
	}
	return out, rows.Err()
}

// SaveMapPositions 只更新传入的节点，其余节点位置不变，避免多个页面互相覆盖。
func (s *Store) SaveMapPositions(ctx context.Context, positions map[string]MapPosition) error {
	if len(positions) == 0 || len(positions) > maxMapPositions {
		return WrapBadRequest(fmt.Sprintf("positions 须包含 1～%d 个节点", maxMapPositions))
	}
	for node, p := range positions {
		if !mapNodeRE.MatchString(node) {
			return WrapBadRequest(fmt.Sprintf("无效的地图节点 %q", node))
		}
		if math.Abs(p.X) > maxMapCoordinate || math.Abs(p.Y) > maxMapCoordinate {
			return WrapBadRequest(fmt.Sprintf("节点 %q 的坐标超出范围", node))
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := s.NowMillis()
	for node, p := range positions {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO map_positions (node, x, y, updated_at) VALUES (?, ?, ?, ?)
			ON CONFLICT(node) DO UPDATE SET x = excluded.x, y = excluded.y, updated_at = excluded.updated_at
		`, node, p.X, p.Y, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ResetMapPositions 清除全部手动位置，恢复自动布局。
func (s *Store) ResetMapPositions(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM map_positions`)
	return err
}
