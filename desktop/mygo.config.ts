// MyGo 桌面端配置。不引用 mygo-cli，由 bun 或 node 直接执行，无需安装依赖
import fs from "node:fs";
import path from "node:path";

// 读取项目根目录的 .env（KEY=VALUE），与 Makefile、Vite、后端共用
function readConfigFile(file: string): Record<string, string> {
  const out: Record<string, string> = {};
  if (!fs.existsSync(file)) return out;
  for (const raw of fs.readFileSync(file, "utf8").split(/\r?\n/)) {
    const line = raw.trim().replace(/^export\s+/, "");
    const i = line.indexOf("=");
    if (!line || line.startsWith("#") || i <= 0) continue;
    let value = line.slice(i + 1).trim();
    const quoted = /^(["']).*\1$/.test(value);
    value = quoted ? value.slice(1, -1) : value.replace(/\s+#.*$/, "");
    out[line.slice(0, i).trim()] = value;
  }
  return out;
}

const fileConfig = readConfigFile(process.env.BERTHPORT_CONFIG || path.resolve("../.env"));
// 优先级：环境变量 > .env > 默认值
const frontendPort = process.env.FRONTEND_PORT || fileConfig.FRONTEND_PORT || "5173";

export default {
  name: "BerthPort",
  identifier: "com.berthport.desktop",
  // 发布时由 CI 按 git tag 传入（v1.2.0 → 1.2.0），本地构建使用默认值
  version: process.env.BERTHPORT_VERSION || "0.1.0",
  updates: {
    publicKey: fs.readFileSync("update-keys/mygo-update.pub", "utf8").trim(),
    github: "mir-xiong/BerthPort",
  },
  // mygo dev：启动前端开发服务器，窗口加载它（/api 由 Vite 转发到桌面端进程内的后端）
  devUrl: `http://127.0.0.1:${frontendPort}`,
  devCommand: "pnpm --dir ../frontend exec vite --host 127.0.0.1",
  // mygo build：先构建前端并嵌入后端，窗口加载后端提供的页面，因此 MyGo 自身不嵌入前端
  buildCommand: "make -C .. build-frontend",
  out: "build",
};
