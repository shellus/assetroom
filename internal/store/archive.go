package store

import (
	"encoding/json"
	"strings"
)

// ProjectArchive 是项目 spec.archive 的内容；存在该字段即表示项目已归档，不再出现在默认清单中。
type ProjectArchive struct {
	ArchivedAt int64  `json:"archived_at"`
	Reason     string `json:"reason"`
	Location   string `json:"location,omitempty"`
	Restore    string `json:"restore,omitempty"`
}

// ArchiveFilter 决定列表查询如何处理已归档项目，零值为排除。
type ArchiveFilter int

const (
	ArchiveExclude ArchiveFilter = iota
	ArchiveOnly
	ArchiveInclude
)

func (a Asset) archivedAt() *int64 {
	if a.Kind != string(KindProject) {
		return nil
	}
	var spec struct {
		Archive *ProjectArchive `json:"archive"`
	}
	if err := json.Unmarshal(a.Spec, &spec); err != nil || spec.Archive == nil {
		return nil
	}
	return &spec.Archive.ArchivedAt
}

func (f ArchiveFilter) keeps(a Asset) bool {
	return f == ArchiveInclude || (a.archivedAt() != nil) == (f == ArchiveOnly)
}

// validateArchive 校验 spec.archive：仅项目可归档，且必须写明时间与原因。
func validateArchive(kind AssetKind, spec json.RawMessage) error {
	var top struct {
		Archive json.RawMessage `json:"archive"`
	}
	if err := json.Unmarshal(spec, &top); err != nil || kind != KindProject || len(top.Archive) == 0 || string(top.Archive) == "null" {
		return nil
	}
	var ar ProjectArchive
	if err := json.Unmarshal(top.Archive, &ar); err != nil {
		return WrapBadRequest("spec.archive 必须为对象，含 archived_at（UTC 毫秒整数）与文本字段 reason、location、restore")
	}
	if ar.ArchivedAt <= 0 || strings.TrimSpace(ar.Reason) == "" {
		return WrapBadRequest("归档项目必须填写 spec.archive.archived_at（UTC 毫秒）与 spec.archive.reason")
	}
	return nil
}
