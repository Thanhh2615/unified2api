export interface LogsCopyBundle {
  readonly cmdcodeName: string;
  readonly cmdcodeShort: string;
  readonly opencodeName: string;
  readonly opencodeShort: string;
  readonly filterAll: string;
  readonly filterOk: string;
  readonly filterErrors: string;
  readonly clickToExpand: string;
  readonly expandRow: string;
  readonly collapseRow: string;
  readonly copyPayload: string;
  readonly copiedPayload: string;
  readonly payloadLabel: string;
  readonly traceLabel: string;
  readonly errorLabel: string;
  readonly rawLabel: string;
  readonly metaTime: string;
  readonly metaProvider: string;
  readonly metaProtocol: string;
  readonly metaModel: string;
  readonly metaAccount: string;
  readonly metaProxy: string;
  readonly metaStatus: string;
  readonly metaLatency: string;
  readonly metaHops: string;
  readonly metaTtfb: string;
  readonly metaTokens: string;
  readonly metaChars: string;
  readonly metaUpstream: string;
  readonly metaMode: string;
  readonly modeStream: string;
  readonly modeSync: string;
  readonly metaSeq: string;
  readonly systemSource: string;
  readonly subtitleAllProviders: string;
}

const LOGS_COPY_VI: LogsCopyBundle = {
  cmdcodeName: "Command Code",
  cmdcodeShort: "CmdCode",
  opencodeName: "OpenCode",
  opencodeShort: "OpenCode",
  filterAll: "Tất cả",
  filterOk: "2xx",
  filterErrors: "4xx / 5xx",
  clickToExpand: "Nhấn một dòng để mở rộng chi tiết",
  expandRow: "Mở chi tiết",
  collapseRow: "Thu gọn chi tiết",
  copyPayload: "Sao chép",
  copiedPayload: "Đã sao chép",
  payloadLabel: "Nội dung chi tiết",
  traceLabel: "Chi tiết sự kiện",
  errorLabel: "Lỗi",
  rawLabel: "Dữ liệu gốc",
  metaTime: "Thời gian",
  metaProvider: "Provider",
  metaProtocol: "Endpoint / Nguồn",
  metaModel: "Model",
  metaAccount: "Key / Tài khoản",
  metaProxy: "Nhóm / Proxy",
  metaStatus: "Trạng thái",
  metaLatency: "Độ trễ",
  metaHops: "Số hop",
  metaTtfb: "TTFB / Tổng",
  metaTokens: "Tokens (Vào / Ra)",
  metaChars: "Ký tự (Prompt / Phản hồi)",
  metaUpstream: "Model Upstream",
  metaMode: "Chế độ",
  modeStream: "Stream",
  modeSync: "Thường",
  metaSeq: "Thứ tự",
  systemSource: "Nguồn",
  subtitleAllProviders:
    "Theo dõi trực tiếp log từ 9 provider (Claude, OpenRouter, Cloudflare, NVIDIA NIM, Gemini, CodeBuddy, ChatGPT, Command Code, OpenCode); bí mật được ẩn tự động.",
};

const LOGS_COPY_EN: LogsCopyBundle = {
  cmdcodeName: "Command Code",
  cmdcodeShort: "CmdCode",
  opencodeName: "OpenCode",
  opencodeShort: "OpenCode",
  filterAll: "All",
  filterOk: "2xx",
  filterErrors: "4xx / 5xx",
  clickToExpand: "Click a row to expand details",
  expandRow: "Expand details",
  collapseRow: "Collapse details",
  copyPayload: "Copy",
  copiedPayload: "Copied",
  payloadLabel: "Detailed Payload",
  traceLabel: "Event Details",
  errorLabel: "Error",
  rawLabel: "Raw Entry",
  metaTime: "Time",
  metaProvider: "Provider",
  metaProtocol: "Endpoint / Source",
  metaModel: "Model",
  metaAccount: "Key / Account",
  metaProxy: "Group / Proxy",
  metaStatus: "Status",
  metaLatency: "Latency",
  metaHops: "Hops",
  metaTtfb: "TTFB / Total",
  metaTokens: "Tokens (In / Out)",
  metaChars: "Chars (Prompt / Response)",
  metaUpstream: "Upstream Model",
  metaMode: "Mode",
  modeStream: "Stream",
  modeSync: "Sync",
  metaSeq: "Seq",
  systemSource: "Source",
  subtitleAllProviders:
    "Unified live logs across all 9 providers (Claude, OpenRouter, Cloudflare, NVIDIA NIM, Gemini, CodeBuddy, ChatGPT, Command Code, OpenCode); secrets are redacted.",
};

export function getLogsText(langOrLocale: string): LogsCopyBundle {
  const norm = langOrLocale.trim().toLowerCase();
  return norm === "vi" || norm.startsWith("vi-") ? LOGS_COPY_VI : LOGS_COPY_EN;
}
