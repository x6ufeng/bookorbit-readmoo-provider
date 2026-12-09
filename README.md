# bookorbit-readmoo-provider

为 [BookOrbit](https://github.com/bookorbit/bookorbit) 打造的 **Readmoo（讀墨）** 外部元数据源（External Metadata Provider），遵循 `book-metadata-provider` HTTP 协议规范。

## 功能特性

- 零第三方依赖纯 Go 实现，打包为极简 `scratch` 容器镜像（约 5 MB，支持 `linux/amd64` 与 `linux/arm64`）
- 对接 Readmoo 官方 JSON API（无需无头浏览器，无 WAF 问题）
- 支持按 **书名（繁/简体均可）**、**作者**、**ISBN** 搜索，以及按 **Readmoo ID** 精确查询详情（`GET /book/{id}`）；在搜索框直接粘贴读墨链接（如 `https://readmoo.com/book/210202700000101`）或 15 位 ID 也可直接拉取（适用于「銷售結束」已停售书籍）
- 自动识别电子书（`book`）、漫画（`comic`）和有声书（`audiobook`）
- 返回完整元数据：书名、副标题、作者、演播者（有声书）、出版社、出版日期、纯文本简介、高清封面、ISBN-13/10、系列名称与系列序号、分类标签、评分与评分人数、页数/时长、语言代码、原书链接

## 接口清单

- `GET /provider/info`：元数据源声明信息
- `GET /search?query=...&author=...&isbn=...&mediaType=...&limit=...`：搜索书籍
- `GET /book/{id}`：按 Readmoo ID 查询详情（不存在返回 `404`）
- `GET /health`：健康检查

## 环境变量

| 变量名 | 默认值 | 说明 |
| --- | --- | --- |
| `PORT` | `8080` | 监听端口 |
| `AUTH_TOKEN` | 空 | 可选，设置后请求 `/search` 与 `/book/{id}` 需携带相同的 `Authorization` 请求头 |
| `MIN_INTERVAL_MS` | `150` | 请求 Readmoo 上游 API 的最小间隔（毫秒） |
| `READMOO_CLIENT_ID` | 内置公开 client_id | 可选，自定义 Readmoo API `client_id` |
| `SEARXNG_URL` | 空 | 可选（推荐），填内网 SearXNG 地址（如 `http://searxng:8080`），当 Readmoo 官方搜索搜不到「銷售結束」停售书时自动兜底查找并跳转拉取完整详情（支持 JSON 与默认 HTML，免改 SearXNG 配置） |
| `TAVILY_API_KEY` | 空 | 可选，使用 Tavily Search API 作为停售书自动兜底（免额 1000 次/月） |
| `BRAVE_API_KEY` | 空 | 可选，使用 Brave Search API 作为停售书自动兜底 |

## 在 Dockge 上部署

1. 在 Dockge 中点击 **+ Compose**，命名例如 `bookorbit`。
2. 将本仓库中的 [`compose.yaml`](compose.yaml) 内容粘贴到 Compose 编辑器。
3. 在 Dockge 右侧的 `.env` 区域填写环境变量（请把密码和密钥替换为随机字符串）：

```env
APP_PORT=3000
BOOKS_HOST_PATH=/path/to/your/books
APP_URL=http://你的服务器IP:3000
TZ=Asia/Shanghai
PUID=1000
PGID=1000

POSTGRES_USER=bookorbit
POSTGRES_PASSWORD=请替换为强密码
POSTGRES_DB=bookorbit

JWT_SECRET=请替换为至少32位随机字符串
SETUP_BOOTSTRAP_TOKEN=请替换为随机初始化口令
```

4. 点击 **Deploy** 启动整个栈。

> 如果你已经在 Dockge 里部署了 BookOrbit，只需要把 `compose.yaml` 里的 `readmoo:` 服务片段加到现有 BookOrbit Stack 中并重新部署即可。

## 在 BookOrbit 后台接入

1. 打开 BookOrbit → **Settings → Metadata → Providers → External → Add provider**
2. **Address** 填写：`http://readmoo:8080`
3. 开启 **Allow private address**（同 Docker 内网必须勾选）
4. 保存后点击 **Test**，测试通过后打开开关
5. 点击 **Use in field rules** 或在 **Settings → Metadata → Field Rules** 中调整 `Readmoo 讀墨` 的字段优先级

## 本地运行与验收

```bash
# 运行单元测试
go test -v ./...

# 启动服务
go run .

# 使用 BookOrbit 官方 conformance 工具验收
git clone https://github.com/bookorbit/bookorbit-metadata-providers.git /tmp/bmp
cd /tmp/bmp/conformance
go run . -url http://localhost:8080 -query "三體"
```
