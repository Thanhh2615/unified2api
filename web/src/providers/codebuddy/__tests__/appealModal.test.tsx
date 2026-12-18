import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { I18nProvider } from "../../../i18n";
import { ToastProvider } from "../../../components/Toast";
import {
  buildMailtoHref,
  CodeBuddyAppealModal,
  safeHttpUrl,
} from "../components/CodeBuddyAppealModal";
import type { CodeBuddyAccount } from "../types";

const RESTRICTED_ACCOUNT: CodeBuddyAccount = {
  id: "cb-restricted-1",
  name: "newnew261500@gmail.com",
  email: "newnew261500@gmail.com",
  user_id: "uid-11140-test",
  enabled: true,
  status: "restricted",
  region: "intl",
  auth_kind: "oauth",
  credential_masked: "eyJ...abc",
  has_refresh_token: true,
  created_at: "2026-12-15T00:00:00Z",
  updated_at: "2026-12-18T00:00:00Z",
  fail_count: 1,
  total_requests: 12,
  prompt_tokens: 1000,
  completion_tokens: 200,
  last_error:
    '{"code":11140,"msg":"request illegal","requestId":"177c2afb2553937ea0c40c0647883866","displayMsg":{"en":"Your account has been restricted due to unusual activity"}}',
};

describe("CodeBuddyAppealModal", () => {
  it("sanitizes upstream redirect URLs to http/https only", () => {
    expect(safeHttpUrl("https://cloud.tencent.com/login/saas/jumpLoginByCode?code=abc")).toBe(
      "https://cloud.tencent.com/login/saas/jumpLoginByCode?code=abc",
    );
    expect(safeHttpUrl("javascript:alert(1)")).toBe("");
    expect(safeHttpUrl("data:text/html,<script>alert(1)</script>")).toBe("");
    expect(safeHttpUrl("not a url")).toBe("");
    expect(safeHttpUrl("")).toBe("");
  });

  it("builds dynamic mailto href reflecting edited appeal body and region support email", () => {
    const intlHref = buildMailtoHref(
      "intl",
      "workbuddycode_ai@tencent.com",
      "177c2afb2553937ea0c40c0647883866",
      "Custom edited appeal note",
    );
    expect(intlHref).toContain("mailto:workbuddycode_ai@tencent.com?");
    expect(intlHref).toContain("cc=codebuddy_ai%40tencent.com");
    expect(intlHref).toContain("RequestID%20177c2afb2553937ea0c40c0647883866");
    expect(intlHref).toContain("body=Custom%20edited%20appeal%20note");

    const cnHref = buildMailtoHref("cn", "codebuddy@tencent.com", "req-cn", "CN appeal");
    expect(cnHref).toContain("mailto:codebuddy@tencent.com?");
    expect(cnHref).not.toContain("cc=");
    expect(cnHref).toContain("body=CN%20appeal");
  });

  it("renders quick appeal dialog with account identifiers, official support portal, and mailto shortcut", () => {
    const html = renderToStaticMarkup(
      <I18nProvider>
        <ToastProvider>
          <CodeBuddyAppealModal account={RESTRICTED_ACCOUNT} onClose={() => {}} />
        </ToastProvider>
      </I18nProvider>,
    );

    expect(html).toContain("newnew261500@gmail.com");
    expect(html).toContain("uid-11140-test");
    expect(html).toContain("177c2afb2553937ea0c40c0647883866");
    expect(html).toContain("https://console.tencentcloud.com/workorder/category");
    expect(html).toContain('rel="noopener noreferrer"');
    expect(html).toContain("mailto:workbuddycode_ai@tencent.com?");
  });

  it("renders no dialog markup when closed (account is null)", () => {
    const html = renderToStaticMarkup(
      <I18nProvider>
        <ToastProvider>
          <CodeBuddyAppealModal account={null} onClose={() => {}} />
        </ToastProvider>
      </I18nProvider>,
    );
    expect(html).not.toContain('role="dialog"');
    expect(html).not.toContain("<textarea");
  });
});
