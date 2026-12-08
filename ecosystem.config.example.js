/**
 * EXAMPLE ONLY — DO NOT START WHILE LEGACY SERVICES ARE RUNNING.
 *
 * Legacy PM2 processes (such as `opencode2api-local` and `claude2api`) already
 * bind to production ports 127.0.0.1:8080, 127.0.0.1:8081, and 127.0.0.1:8789.
 *
 * Before performing a manual cutover with PM2:
 *   1. Build the binary (`.\scripts\build.ps1`).
 *   2. Import configs and SQLite state safely into `.\data\` (`-import-only`).
 *   3. Smoke-test side by side on isolated ports (`18080/18081/18789`) via
 *      `.\scripts\run-test-instance.ps1`.
 *   4. Stop the legacy PM2 processes manually, then copy this file to
 *      `ecosystem.config.js`, replace the placeholder paths below, and start it.
 */
module.exports = {
  apps: [
    {
      name: "Unified2API",
      cwd: "C:\\path\\to\\unified2api",
      script: "C:\\path\\to\\unified2api\\unified2api.exe",
      args: ["-config", ".\\data\\config.json"],
      interpreter: "none",
      exec_mode: "fork",
      instances: 1,
      autorestart: true,
      watch: false,
      max_restarts: 10,
      min_uptime: "10s",
      restart_delay: 3000,
      windowsHide: true,
      out_file: "C:\\path\\to\\unified2api\\logs\\pm2-out.log",
      error_file: "C:\\path\\to\\unified2api\\logs\\pm2-err.log",
      merge_logs: true,
      time: true,
      env: {
        TZ: "UTC"
      }
    }
  ]
};
