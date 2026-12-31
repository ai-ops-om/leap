// Shared by native and adapted action menus. Explicit per-action icons take priority.
export function menuIcon(id: string, text = ""): string {
  const command = String(id || "").toLowerCase();
  if (/delete|remove|cleanup|detach/.test(command)) return "trash";
  if (/edit|password|permission/.test(command)) return "pen";
  if (/test|bindings|connect/.test(command)) return "link";
  if (/log/.test(command)) return "log";
  if (/cancel|revoke/.test(command)) return "close";
  if (/restart|retry/.test(command)) return "restart";
  if (/reload|sync|apply|auto/.test(command)) return "refresh";
  if (/rollback/.test(command)) return "previous";
  if (/deploy|update/.test(command)) return "upload";
  if (/disable|stop/.test(command)) return "stop";
  if (/enable|start/.test(command)) return "start";
  if (/nodes|target/.test(command)) return "nodes";
  if (/region/.test(command)) return "network";
  if (/schedule/.test(command)) return "clock";
  if (/sessions|exec|commands/.test(command)) return "terminal";
  if (/channel/.test(command)) return "notification";
  if (/config|mappings|allowlist|gitlab/.test(command)) return "settings";
  if (/启用|启动/.test(text)) return "start";
  if (/停用|禁用|停止/.test(text)) return "stop";
  return "settings";
}
