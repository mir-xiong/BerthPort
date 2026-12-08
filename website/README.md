# BerthPort 官网

官网是独立的 Astro 静态站点，管理后台仍然位于根目录的 `frontend/`。

## 本地开发

```bash
pnpm install
pnpm dev
```

默认打开 `http://127.0.0.1:4321`。

首页默认使用浅色主题，点击右上角主题按钮可以切换深色主题。主题选择会保存在当前浏览器中。

使用指南位于 `/guide`，包含安装启动、节点导入、标签分组、端口映射、配置同步和常见问题，并配有管理后台截图。

## 构建

```bash
pnpm check
pnpm build
```

构建产物在 `dist/`。

## Cloudflare Pages

官网可以使用 GitHub Actions 构建并通过 Wrangler 发布到 Cloudflare Pages。工作流会先通过 Cloudflare API 检查项目是否存在，不存在时自动创建 Direct Upload 项目。项目名来自 GitHub Actions 变量 `CLOUDFLARE_PAGES_PROJECT`。

在 GitHub 仓库的 **Settings → Secrets and variables → Actions** 中配置以下内容：

| 类型 | 名称 | 用途 |
|------|------|------|
| Secret | `CLOUDFLARE_API_TOKEN` | Cloudflare API Token，需要 Pages 编辑权限 |
| Secret | `CLOUDFLARE_ACCOUNT_ID` | Cloudflare Account ID |
| Variable | `CLOUDFLARE_PAGES_PROJECT` | Cloudflare Pages 项目名 |
| Variable | `PUBLIC_SITE_URL` | 正式域名，例如 `https://berthport.example.com` |

API Token 不要使用 Global API Key。创建 Token 时只授予目标账户的 Cloudflare Pages 编辑权限。

工作流文件位于 `.github/workflows/website.yml`，只在 `main` 分支的官网文件发生变化时执行，也可以通过 GitHub Actions 页面手动运行。

如果使用 Cloudflare 控制台的 Git 集成，就不需要这个工作流。两种部署方式应选择其中一种，当前工作流使用 Direct Upload 项目。

GitHub Actions 使用以下构建配置：

| 配置项 | 值 |
|------|------|
| 工作目录 | `website` |
| 安装命令 | `pnpm install --frozen-lockfile` |
| 检查命令 | `pnpm check` |
| 构建命令 | `pnpm build` |
| 发布目录 | `website/dist` |
| Node.js | `24` |

正式域名确定后，在环境变量中设置 `PUBLIC_SITE_URL`。官网会据此输出 Canonical 和 Open Graph 图片地址。
