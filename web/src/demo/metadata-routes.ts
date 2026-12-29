import type { Schema } from '../api/types'
import { type DemoRequest } from './state'

export function metadataRoutes({ state, now, recomputeUserQuota, recordPublication, save, json, fail, p, method, body, key, signature }: DemoRequest) {
  if (method === 'POST' && p === '/users/delete') {
    if (!Array.isArray(body?.users) || body.users.length < 1 || body.users.length > 50 || new Set(body.users.map((u: Schema['UserVersion']) => u.id)).size !== body.users.length) return fail('INVALID_REQUEST', '每次请选择 1 至 50 位不同用户', 422)
    const users: Schema['User'][] = []
    for (const item of body.users as Schema['UserVersion'][]) {
      const user = state.users.find(u => u.id === item.id)
      if (!user) return fail('NOT_FOUND', '用户不存在', 404)
      if (user.metadata_version !== item.version || user.revision !== item.revision) return fail('STALE_REVISION', '用户状态或资料已变化，请刷新后重试', 409)
      if (!user.archived || user.status !== 'disabled' || user.subscription_state !== 'revoked' || state.operations.some(o => o.user_id === user.id && !['completed','superseded'].includes(o.state))) return fail('DELETE_NOT_READY', '仅可删除已归档且撤销完成的用户', 409)
      users.push(user)
    }
    for (const user of users) {
      state.users = state.users.filter(u => u.id !== user.id)
      delete state.publications?.[user.id]
      state.operations.forEach(o => { if (o.user_id === user.id) o.user_id = null })
      state.userAudits ??= {}; (state.userAudits[user.id] ??= []).unshift({ action: 'delete_user', summary: '删除已归档用户，保留历史', created_at: new Date(now()).toISOString() })
    }
    const result = { saved: true, count: users.length }
    state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
  }
  if(method==='POST' && (p==='/users/archive' || /^\/users\/[^/]+\/(metadata|subscription-reset|quota-reset)$/.test(p))) {
    let result:unknown
    const appendAudit=(id:string,action:string,summary:string)=>{state.userAudits??={};(state.userAudits[id]??=[]).unshift({action,summary,created_at:new Date(now()).toISOString()})}
    if(p==='/users/archive'){
      const users=body.users.map((item:Schema['UserVersion'])=>({item,user:state.users.find(u=>u.id===item.id)})) as {item:Schema['UserVersion'];user:Schema['User']|undefined}[]
      for(const {item,user} of users){if(!user || user.metadata_version!==item.version || user.revision!==item.revision)return fail('STALE_REVISION','用户状态已变化，请刷新后重试',409);if(body.archived && (user.status!=='disabled' || user.subscription_state!=='revoked' || state.operations.some(op=>op.user_id===user.id && !['completed','superseded'].includes(op.state))))return fail('ARCHIVE_NOT_READY','先完成用户禁用和所有节点撤销后归档',409)}
      for(const {user} of users){user!.archived=body.archived;user!.archived_at=body.archived?new Date(now()).toISOString():null;user!.metadata_version++;appendAudit(user!.id,body.archived?'archive_user':'restore_user','更新归档状态，保留身份和历史')}
      result={saved:true,count:users.length}
    } else {
      const user=state.users.find(u=>u.id===p.split('/')[2]);if(!user)return fail('NOT_FOUND','用户不存在',404)
      if(p.endsWith('/metadata')){if(user.metadata_version!==body.version)return fail('STALE_REVISION','用户资料已变化，请重新打开编辑',409);user.display_name=body.display_name.trim();user.note=body.note;user.expires_at=body.expires_at||null;user.quota_limit_bytes=body.quota_limit_bytes||'0';if(typeof body.quota_reset_day==='number')user.quota_reset_day=body.quota_reset_day;recomputeUserQuota(user);user.metadata_version++;result={saved:true,version:user.metadata_version};appendAudit(user.id,'edit_user','编辑用户名称、备注与配额有效期')}
      else if(p.endsWith('/quota-reset')){if(user.metadata_version!==body?.version)return fail('STALE_REVISION','用户资料已变化，请重新打开操作',409);if(!body?.reason?.trim())return fail('INVALID_REQUEST','请填写重置原因。',422);user.quota_upload_bytes='0';user.quota_download_bytes='0';recomputeUserQuota(user);user.metadata_version++;result={saved:true,version:user.metadata_version,quota_used_bytes:'0'};appendAudit(user.id,'reset_user_quota',body.reason.trim())}
      else {if(user.revision!==body.revision || user.subscription_generation!==body.generation)return fail('STALE_REVISION','订阅已变化，请刷新',409);if(user.status!=='active' || user.subscription_state!=='published')return fail('NOT_READY','订阅未发布或用户已禁用',409);user.subscription_generation++;state.linkRevisions??={};state.linkRevisions[user.id]=(state.linkRevisions[user.id]??user.revision)+1;result={saved:true,generation:user.subscription_generation};appendAudit(user.id,'reset_subscription',body.reason);recordPublication(user)}
    }
    state.managementRequests??={};state.managementRequests[key!]={signature,result};save();return json(result)
  }
}
