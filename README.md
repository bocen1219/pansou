# PanSou（自用维护版）

> 本仓库是 [**fish2018/PanSou**](https://github.com/fish2018/pansou) 的**个人自用 fork**。
> 上游才是主项目；这里只放自己在用的几处修复，方便打自用镜像。
> **只是要用 PanSou 的话，请直接用上游仓库和官方镜像**——见下一节。

## 致谢与支持原作者

PanSou 由 **fish2018** 开发并持续维护，采用 MIT 开源协议。搜索调度、二级缓存、插件体系、TG 频道搜索、各网盘插件等核心能力都来自上游，本 fork 只是在其上做了很小的修补。

- 上游仓库：<https://github.com/fish2018/pansou>
- 上游镜像：`ghcr.io/fish2018/pansou`（纯 API）/ `ghcr.io/fish2018/pansou-web`（前后端一体）
- 上游文档：[系统设计文档](https://github.com/fish2018/pansou/blob/main/docs/系统开发设计文档.md)、[插件开发指南](https://github.com/fish2018/pansou/blob/main/docs/插件开发指南.md)
- 上游常见问题：[issues/46](https://github.com/fish2018/pansou/issues/46)、[TG/QQ频道/插件/微博说明](https://github.com/fish2018/pansou/issues/4)

**建议把支持给原作者：**

1. 去 [fish2018/pansou](https://github.com/fish2018/pansou) 点 **Star**（不必给本 fork 点）。
2. 通用的 Bug / 需求优先到**上游**提 issue 或 PR；上游修复后本 fork 直接同步。
3. 日常部署优先使用**官方镜像**；本 fork 只是为了带上下面这几处自用补丁。
4. 如上游作者提供了赞助/捐赠渠道，请按上游 README / issue 的方式直接支持作者。

## 本 fork 改了什么

改动集中在 QQ 频道插件 `plugin/qqpd`，主流程与其它插件保持原样，便于随时合并上游。

### 1. qqpd：解析 `ori_contents` 卡片链接，修复「频道里看得见、PanSou 搜不到」

QQ 频道新格式的资源帖把真实链接放在条目的 `ori_contents`（base64 包裹的 protobuf）里，`content` 只剩片单文字和「[链接] 网页链接」占位符。
上游插件只对 `content` 跑网盘链接正则，且会过滤掉 `len(Links) == 0` 的条目，于是这类帖子整条被丢弃。

本 fork 在 `extractResultInfo` 中新增 `decodeOriContents()`，对 `ori_contents` 做 base64 解码并提取 URL，与 `content` 里解析出的链接**合并、按 URL 去重**后一起返回。

### 2. qqpd：补全移动云盘（139）链接域名并过滤碎片

- 移动云盘链接正则补上 `yun.139.com`、`cloud.139.com`、`pan.139.com`、`caiyun.139.com`、`caiyun.feixin.10086.cn`；
- 过滤没有 `/w/i/` 的 `shareweb` 根链（不是有效分享，避免返回垃圾链接）。

### 3. qqpd：合集贴标题改取正文中命中搜索词的那一行

一条帖子常同时列多部片。搜索其中一部时，标题不再显示第一条片名，而是取正文里包含关键词的那一行；找不到时仍回退原标题。

### 4. qqpd：cookie 有效期从写死 2 天改为可配置

上游登录成功后 `ExpireAt = now + 2 天`，到期会直接清空 cookie。QQ 实际 cookie 往往更久，本 fork 默认放宽到 **7 天**，可用环境变量覆盖：

```yaml
environment:
  - QQPD_COOKIE_DAYS=7   # 可选，默认 7
```

### 5. qqpd：移植移动云盘 App 口令（`/*xxxx:/`）解析

频道帖里常见移动云盘的 App 口令（形如 `/*99Hgc7ZCKQoW:/`）。本 fork 把它移植进了 Go 插件（`plugin/qqpd/kouling.go`）：

- 走 139 的公开口令接口（XML + AES-192-CBC，无需登录）换出真实分享链接和提取码；
- 顺手列一次分享目录（AES-128），视频文件编号连续 1..N 时给标题补「全N集」，否则补「共N集」；
- 带 6 小时内存缓存 / 30 分钟失败缓存；每条帖子最多解析 3 个口令，12 秒超时，失败静默跳过。

### 6. 文档：重写 README

把仓库定位说明改成「自用维护版」，补充改动清单、上游致谢、开源协议说明（即本文件）。

> 后续新改动会继续用中文提交信息，并更新本节。

## 自己构建镜像（可选）

```bash
git clone https://github.com/bocen1219/pansou.git
cd pansou
docker build -t pansou:self .
docker run -d --name pansou \
  -p 18090:8888 \
  -e ENABLED_PLUGINS=qqpd,weibo,woniu,488run \
  -e QQPD_COOKIE_DAYS=7 \
  pansou:self
```

也可以参考仓库里的 `docker-compose.yml`，把 `image:` 换成本地构建的 `pansou:self`；`ENABLED_PLUGINS`、`CHANNELS`、`CACHE_*`、`AUTH_*` 等环境变量含义与上游完全一致，详见上游 README。

## 与上游同步

```bash
git remote add upstream https://github.com/fish2018/pansou.git
git fetch upstream
git merge upstream/main
go test ./plugin/qqpd/
```

本 fork 的改动都在 `plugin/qqpd`，冲突一般只出现在这个目录。

## 接口与配置

API（`/api/search`、`/api/check/links`、`/api/health` 等）和环境变量与本 fork 从上游分叉时的版本完全一致，请直接看上游 README 与文档，这里不再重复一份以免和上游脱节。

## 许可证

- 本项目与上游一致，采用 **MIT License**，详见 [LICENSE](LICENSE)。
- 原始版权归 **fish2018** 所有（`Copyright (c) 2025 fish2018`）；本 fork 保留原版权与许可声明，修改部分同样以 MIT 发布。
- 再分发或二次修改时请保留 `LICENSE` 中的版权声明与许可文本。

## 免责声明

PanSou 及本 fork 仅供学习与研究使用，请勿用于任何形式的盈利目的；使用请遵守所在地法律法规和网盘服务商的协议，风险由使用者自行承担。
