// 本文件只承载升级前没有关联助手消息的登录请求，与消息内卡片共用凭据表单。
import { useContext, useState } from 'react';
import { CredentialForm } from '../credentials/CredentialForm.js';
import { InteractionContext } from '../forms/context.js';

// 抽屉保持可折叠，收起时卸载输入框并清除密码草稿。
export function CredentialRequestDrawer() {
  const login = useContext(InteractionContext)?.credential;
  const [collapsed, setCollapsed] = useState(false);
  if (!login) return null;
  const { request } = login;
  return (
    <section
      className="relative z-[1] pointer-events-auto mx-3.5 flex min-w-0 flex-col gap-2 rounded-t-[18px] border border-b-0 border-bubble-border bg-drawer-surface px-4 pt-2 pb-[26px] text-ink shadow-drawer max-[600px]:mx-2 max-[600px]:px-3 max-[600px]:pb-6"
      aria-label={'登录 ' + request.site}
    >
      <button
        type="button"
        className="flex min-w-0 items-center justify-between gap-2 text-left"
        aria-expanded={!collapsed}
        disabled={login.busy}
        onClick={() => setCollapsed(!collapsed)}
      >
        <span className="flex min-w-0 flex-wrap items-center gap-2 text-[16px] leading-6 font-semibold [overflow-wrap:anywhere]">
          登录 {request.site_name}
          {request.site_name !== request.site && <span className="ui-badge">{request.site}</span>}
        </span>
        <span className="ui-link shrink-0">{collapsed ? '展开' : '收起'}</span>
      </button>
      {!collapsed && (
        <div className="max-h-[min(320px,42dvh)] overflow-y-auto p-1 scrollbar-thin-line">
          <CredentialForm login={login} />
        </div>
      )}
    </section>
  );
}
