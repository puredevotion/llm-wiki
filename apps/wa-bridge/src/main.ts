import QRCode from "qrcode";
import { BaileysSocket } from "./baileys-socket.js";
import { Bridge, type Logger } from "./bridge.js";
import { loadConfig } from "./config.js";
import { createServer } from "./server.js";

// One JSON line per event. Callers only pass non-sensitive fields (never bodies or tokens).
function line(level: string): Logger["info"] {
  return (msg, fields) => console.log(JSON.stringify({ level, msg, ...fields, time: new Date().toISOString() }));
}
const log: Logger = { info: line("info"), warn: line("warn"), error: line("error") };

const cfg = loadConfig(process.env);
const bridge = new Bridge({
  socket: new BaileysSocket(cfg.authDir),
  sendPerMinute: cfg.sendPerMinute,
  bufferSize: cfg.bufferSize,
  renderQr: (qr) => QRCode.toDataURL(qr, { margin: 1, width: 320 }),
  log,
});
const server = createServer({ bridge, token: cfg.token, log });
server.listen(cfg.port, cfg.host, () => log.info("wa-bridge listening", { host: cfg.host, port: cfg.port }));
void bridge.start();

for (const sig of ["SIGTERM", "SIGINT"] as const) {
  process.on(sig, () => {
    server.close();
    void bridge.stop().finally(() => process.exit(0));
  });
}
