---
name: skill
description: 为 NovaEmby 开发、检查或发布功能插件与网页皮肤。用于选择宿主能力、编写 manifest、搭建插件页面、打包安装和定位协议或授权问题。
---

# Skill

先确认目标 NovaEmby 版本。核对[插件开发教程](../docs/插件开发教程.md)或[皮肤开发教程](../docs/皮肤开发教程.md)中的能力和版本要求。如果安装后的目录只有 `SKILL.md`，从[官方插件仓库](https://github.com/Mzxya/novaemby-plugins)读取同名教程和示例文件。

## 功能插件

1. 从 [`plugins/hello`](../plugins/hello) 选最小可运行的示例，在 `plugins/<id>/` 声明实际用到的配置、事件、路由、元数据和计划任务。以 [`sdk`](../sdk) 的字段和回调为准，保留 `protocol: 1` 并填写经过验证的 `minServerVersion`。带页面或长期存储的插件参考 [`playback-history`](../plugins/playback-history)。
2. 明确每条路由的 `auth`。插件请求使用宿主提供的 `Request.User`，管理页面的写请求使用宿主的 CSRF。按需读取事件，先核对字段和敏感信息，日志与示例使用合成数据。长期数据写 `Host.DataDir()`，检查重启和升级能恢复。
3. 运行 `go test ./...`、`go run ./tools/mkrepo check -plugin plugins/<id>` 和 `go run ./tools/mkrepo build -plugin plugins/<id>`。在对应版本的测试实例安装 ZIP，验证启停、配置和实际权限，再提升 manifest 版本并按仓库流程发布。

## 网页皮肤

1. 按照目标 NovaEmby 版本选择示例。现代协议 2 参考 [Nightline · 冬夜放映](../skins/nightline/skin.json)，协议 1 的旧版参考 [Atelier 清单](https://github.com/Mzxya/novaemby-plugins/blob/skin-atelier-v1.0.0/skins/atelier/skin.json)。用[皮肤开发教程](../docs/皮肤开发教程.md)核对字段与最低宿主版本。0.17.53 的新装饰位置、JPEG、焦点分栏和飘雪需声明相应最低版本。
2. 运行 `go run ./tools/mkrepo check -skin skins/<id>` 和 `go run ./tools/mkrepo build -skin skins/<id>`。检查 ZIP 根目录的 `skin.json`，协议 2 可包含 `theme.css` 和清单声明的 `assets/` 文件。在已激活的测试实例上传皮肤，验证桌面与手机预览、明暗模式、全站默认、个人选择和卸载回退。
3. 希望用户切换明暗时设置 `allowThemeSwitch: true`，同时提供 `light` 与 `dark`，用 `colorScheme` 指定作者默认值。预览确认两套配色、窄屏布局及减少动态效果。
4. 发布时提升 `skin.json` 里的版本号。检查仓库清单的 `skins` 条目、ZIP 下载和校验值，再从皮肤商店安装或更新。
