// Package bootstrap 内嵌面向 Agent 的公开接入指南（guide.md）与零依赖 Python 客户端脚本（ar.py）。
package bootstrap

import _ "embed"

//go:embed guide.md
var GuideMarkdown string

//go:embed ar.py
var ArPythonScript []byte
