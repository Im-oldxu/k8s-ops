import { adminRequest } from './adminApi'
import { AuthError, type Account } from './auth'

export type ManagedAccount = Account & { enabled: boolean }
export type UserGroup = { id: number; name: string; memberIds: number[] }
export type IdentityDirectory = { accounts: ManagedAccount[]; groups: UserGroup[] }

function isID(value: unknown): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value > 0
}

function isManagedAccount(value: unknown): value is ManagedAccount {
  if (!value || typeof value !== 'object') return false
  const account = value as Record<string, unknown>
  return isID(account.id) && typeof account.username === 'string'
    && typeof account.isAdmin === 'boolean' && typeof account.enabled === 'boolean'
}

function isUserGroup(value: unknown): value is UserGroup {
  if (!value || typeof value !== 'object') return false
  const group = value as Record<string, unknown>
  return isID(group.id) && typeof group.name === 'string' && Array.isArray(group.memberIds) && group.memberIds.every(isID)
}

export async function readIdentityDirectory(signal: AbortSignal): Promise<IdentityDirectory> {
  // 先取成员关系，再取账号，让并发建号产生的新成员也能按名字显示。
  const groupData = await adminRequest<{ groups: UserGroup[] }>('/api/groups', { signal })
  if (!Array.isArray(groupData?.groups) || !groupData.groups.every(isUserGroup)) {
    throw new AuthError('用户组列表响应无效，请刷新。')
  }
  const accountData = await adminRequest<{ accounts: ManagedAccount[] }>('/api/accounts', { signal })
  if (!Array.isArray(accountData?.accounts) || !accountData.accounts.every(isManagedAccount)) {
    throw new AuthError('账号列表响应无效，请刷新。')
  }
  return { accounts: accountData.accounts, groups: groupData.groups }
}

export async function createAccount(username: string, password: string, csrfToken: string, signal: AbortSignal) {
  const account = await adminRequest<ManagedAccount>('/api/accounts', {
    method: 'POST', body: { username, password }, csrfToken, signal,
  })
  if (!isManagedAccount(account) || account.username !== username || account.isAdmin || !account.enabled) {
    throw new AuthError('无法确认新账号，请刷新列表核对。')
  }
  return account
}

export async function createGroup(name: string, csrfToken: string, signal: AbortSignal) {
  const group = await adminRequest<UserGroup>('/api/groups', { method: 'POST', body: { name }, csrfToken, signal })
  if (!isUserGroup(group)) throw new AuthError('无法确认新用户组，请刷新列表核对。')
  return group
}

export function changeMembership(groupID: number, accountID: number, method: 'PUT' | 'DELETE',
  csrfToken: string, signal: AbortSignal) {
  return adminRequest<void>(`/api/groups/${groupID}/members/${accountID}`, { method, body: {}, csrfToken, signal })
}

export function disableManagedAccount(id: number, csrfToken: string, signal: AbortSignal) {
  return adminRequest<void>(`/api/accounts/${id}/disable`, { method: 'POST', body: {}, csrfToken, signal })
}
