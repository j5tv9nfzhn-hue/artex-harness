/**
 * Conservative task-intent heuristic for the confirm-mode opening popup
 * (ADR-0008). Precision over recall: a miss simply means no popup and the
 * model decides by rubric as usual; a false positive costs one dialog.
 * Requires a pentest-ish verb AND a target-ish token — casual chat about
 * testing ("明天测试一下这个功能") rarely has both.
 */
const TASK_VERB = /(扫描|渗透|侦察|枚举|爆破|入侵|利用|漏洞挖掘|安全测试|安全评估|红队|钓鱼|提权|横向移动)/;
const TARGET = /(https?:\/\/|\b\d{1,3}(?:\.\d{1,3}){3}\b|\b(?:[a-zA-Z0-9-]+\.)+(?:com|cn|net|org|io|local|internal|test|corp)\b|目标|站点|网站|域名|主机|端口|接口|应用|系统)/i;

export function looksLikeTaskIntent(text) {
  if (!text || typeof text !== "string") return false;
  return TASK_VERB.test(text) && TARGET.test(text);
}
