/** 三组内置类型与网关动作键对应，供设置、统计和详情共用。 */
export const privacyGroups = [
  { key:"secrets", title:"密钥与凭据", labels:{API_KEY:"API Key / Secret",TOKEN:"Token / JWT",PRIVATE_KEY:"私钥",PASSWORD:"密码",AUTH:"认证信息",COOKIE:"Cookie"} },
  { key:"personal", title:"个人信息", labels:{PHONE:"手机号",EMAIL:"邮箱",ID_CARD:"身份证号",BANK_CARD:"银行卡号"} },
  { key:"environment", title:"环境信息", labels:{USERNAME:"用户名",WORKDIR:"工作目录",HOSTNAME:"主机名",PRIVATE_IP:"内网 IP",PUBLIC_IP:"公网 IP",GIT:"Git 仓库",DOMAIN:"内部域名",TIMEZONE:"时区",LOCALE:"语言与区域"} },
] as const;

/** 未登记的类型保留用户的正则名称。 */
const names = new Map([...privacyGroups.flatMap(g => Object.entries(g.labels)), ["TERM","脱敏词"] as const]);

/** 将协议类型转换为显示名。 */
export function privacyLabel(kind:string) {
  return names.get(kind) ?? kind;
}

/** 同一条请求中各类命中位置的数量。 */
export function privacyHits(kinds:Record<string,number>) {
  return Object.entries(kinds ?? {}).map(([key,n])=>privacyLabel(key)+" × "+n).join(" · ");
}
