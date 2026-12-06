# novaemby-plugins

NovaEmby 自建插件仓库（按官方模板 [Mzxya/novaemby-plugins](https://github.com/Mzxya/novaemby-plugins) 的结构搭建）。

仓库地址（添加到 NovaEmby 的插件仓库里）：

```
https://raw.githubusercontent.com/Gbhb831/novaemby-plugins/main/index.json
```

> 本仓库没有官方签名，安装时需要勾选「我了解风险」。

## 插件

| ID | 名称 | 说明 |
|---|---|---|
| `gbhb-playstats` | 播放统计看板 | 合并播放事件为会话记录，统计实际观看时长、看完率，按用户 / 设备 / 内容 / 日期 / 时段出看板，支持 CSV 导出 |

## 开发

结构与官方模板一致：

- `sdk/`、`tools/mkrepo/`、`.github/workflows/release.yml` 来自官方仓库，不要随意改动；官方更新时覆盖同步。
- `plugins/<插件ID>/` 是插件源码，目录名必须等于 manifest 的 `id`。
- 推送 main 后 Actions 自动检查、测试、编译 `linux/amd64` + `linux/arm64`、打包、建 Release 并更新 `index.json`。

本地有 Go 时：

```bash
go test ./...
go run ./tools/mkrepo check -plugin plugins/gbhb-playstats
go run ./tools/mkrepo build -plugin plugins/gbhb-playstats -out dist
```

发布新版本：改代码 → 把 `manifest.json` 的 `version` 加一 → 推送。

调试：把 `dist/<id>-<版本>.zip` 上传到 NovaEmby（`POST /api/v1/admin/plugin/upload?confirmUnsigned=true`），
或在本仓库 Release 页面下载后上传。

插件开发说明见 `docs/插件开发教程.md`。
