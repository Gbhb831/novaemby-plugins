---
name: skill
description: 为 NovaEmby 开发、检查或发布功能插件与网页皮肤。用于选择宿主能力、编写 manifest、搭建插件页面、打包安装和定位协议或授权问题。
---

# Skill

先确认目标 NovaEmby 版本。核对[插件开发教程](../docs/插件开发教程.md)或[皮肤开发教程](../docs/皮肤开发教程.md)中的能力和版本要求。如果安装后的目录只有 `SKILL.md`，从[官方插件仓库](https://github.com/Mzxya/novaemby-plugins)读取同名教程和示例文件。

## 功能插件

1. 从 [`plugins/hello`](../plugins/hello) 选最小可运行的示例，在 `plugins/<id>/` 声明实际用到的配置、事件、路由、元数据和计划任务。以 [`sdk`](../sdk) 的字段和回调为准，保留 `protocol: 1` 并填写经过验证的 `minServerVersion`。带页面或长期存储的插件参考 [`playback-history`](../plugins/playback-history)。
2. 明确每条路由的 `auth`。插件请求使用宿主提供的 `Request.User`，管理页面的写请求使用宿主的 CSRF。根据教程核对订阅清单和可选事件字段。插件依赖新版字段时，用对应的最低宿主版本验证。日志与示例使用合成数据。长期数据写 `Host.DataDir()`，检查重启和升级能恢复。
3. 运行 `go test ./...`、`go run ./tools/mkrepo check -plugin plugins/<id>` 和 `go run ./tools/mkrepo build -plugin plugins/<id>`。在对应版本的测试实例安装 ZIP，验证启停、配置和实际权限，再提升 manifest 版本并按仓库流程发布。

插件或外部集成需要通过 HTTP 查条目、统计或通知入库时，读取[插件开发教程第 5.1 节](../docs/插件开发教程.md#51-调用宿主的-emby-接口)核对宿主 Emby 行为。按目标版本验证返回字段、分页和鉴权。面向用户的媒体库入口使用 `Views`，服务端 API Key 放在 `secret` 配置中。功能插件继续使用协议 1。

## 网页皮肤

1. 按目标宿主版本选示例。协议 2 从 [Nightline · 冬夜放映](../skins/nightline/skin.json) 或 [Atelier · 映室](../skins/atelier/skin.json) 开始。旧版协议 1 用 [Atelier 1.0.0 清单](https://github.com/Mzxya/novaemby-plugins/blob/skin-atelier-v1.0.0/skins/atelier/skin.json)。用[皮肤开发教程](../docs/皮肤开发教程.md)核对字段、包格式和最低宿主版本。
2. 参考[幕间](../skins/screeningroom/skin.json)时，按教程区分公开清单能力与宿主按内置 ID 渲染的布局。新 ID 的最终效果用目标宿主实测。
3. 运行 `go run ./tools/mkrepo check -skin skins/<id>` 和 `go run ./tools/mkrepo build -skin skins/<id>`。检查 ZIP 根目录的 `skin.json`，协议 2 可包含 `theme.css` 和清单声明的 `assets/` 文件。在已激活的测试实例上传皮肤，验证桌面与手机的首页和详情、全站默认、个人选择和卸载回退。皮肤支持明暗切换或动效时，另验两套配色和系统的减少动态效果设置。
4. 发布时提升 `skin.json` 里的版本号。检查仓库清单的 `skins` 条目、ZIP 下载和校验值，再从皮肤商店安装或更新。
