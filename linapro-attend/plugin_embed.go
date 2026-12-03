// 本文件是 linapro-attend 源码插件的资源嵌入入口，随宿主编译一起交付。
// 嵌入内容包含插件清单、目录约定下的 SQL 资源与前端源码资源；
// 宿主启动时按该文件系统发现 manifest/sql 下的安装与卸载 SQL，以及 frontend 下的页面资源。
// 约束：新增插件根目录下的静态资源时，必须同步更新下方的嵌入列表，否则打包后资源缺失；
// 嵌入指令会跳过以点开头的文件，因此空目录占位不能用 .gitkeep。
package pluginattend

import "embed"

// EmbeddedFiles 承载插件清单、目录约定下的 SQL 资源与前端源码资源。
//
//go:embed plugin.yaml frontend manifest
var EmbeddedFiles embed.FS
