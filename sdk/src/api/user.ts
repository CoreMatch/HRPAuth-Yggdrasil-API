import { BackendUrl, buildServiceUrl, getAuthToken, request, type ApiResponse } from '../utils/proxy';

// 解耦后 Game Account (Mojang bind) 字段已迁到本仓库 (yggdrasil-api)，
// 所有 /player/* 调用走 buildServiceUrl 拼接 /yggdrasil-api 前缀。
const PLAYER_BASE = '/player';

export interface PlayerInfo {
  uid: string;
  account_id: number;
  mbe: boolean;
  mojang_uuid: string;
  cbh: boolean;
  skin_sync: boolean;
}

export interface GameProfile {
  id: string;
  name: string;
  model?: string;
}

export type ProfileCreationMode = 'random' | 'custom' | 'mojang';

export const gameProfileEvents = new EventTarget();

function coreAuthHeaders(): Record<string, string> {
  const token = getAuthToken();
  return token ? { Authorization: `Bearer ${token}` } : {};
}

export async function getPlayerInfo(): Promise<ApiResponse<PlayerInfo>> {
  return request<PlayerInfo>(buildServiceUrl(BackendUrl, PLAYER_BASE), {
    method: 'GET',
    cache: 'no-store',
  });
}

export async function enableMojangBind(): Promise<ApiResponse<PlayerInfo>> {
  return request<PlayerInfo>(buildServiceUrl(BackendUrl, `${PLAYER_BASE}/mojang-bind-enable`), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
  });
}

export async function disableMojangBind(): Promise<ApiResponse<PlayerInfo>> {
  return request<PlayerInfo>(buildServiceUrl(BackendUrl, `${PLAYER_BASE}/mojang-bind-disable`), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
  });
}

// 官方皮肤自动同步开关：绑定正版账号后是否自动把官方皮肤镜像到本服。
// 默认开启；关闭后绑定/登录不再覆盖本地皮肤。
export async function enableSkinSync(): Promise<ApiResponse<PlayerInfo>> {
  return request<PlayerInfo>(buildServiceUrl(BackendUrl, `${PLAYER_BASE}/skin-sync-enable`), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
  });
}

export async function disableSkinSync(): Promise<ApiResponse<PlayerInfo>> {
  return request<PlayerInfo>(buildServiceUrl(BackendUrl, `${PLAYER_BASE}/skin-sync-disable`), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
  });
}

export async function createGameProfile(input: {
  mode: ProfileCreationMode;
  uuid?: string;
  username?: string;
  name?: string;
}): Promise<ApiResponse<GameProfile>> {
  return request<GameProfile>(buildServiceUrl(BackendUrl, `${PLAYER_BASE}/profile`), {
    method: 'POST',
    headers: { ...coreAuthHeaders(), 'Content-Type': 'application/json' },
    body: JSON.stringify(input),
  });
}

export async function setDefaultProfile(profileId: string): Promise<ApiResponse<PlayerInfo>> {
  return request<PlayerInfo>(buildServiceUrl(BackendUrl, `${PLAYER_BASE}/profile/set-default`), {
    method: 'POST',
    headers: { ...coreAuthHeaders(), 'Content-Type': 'application/json' },
    body: JSON.stringify({ profile_id: profileId }),
  });
}

export type ManagedProfile = GameProfile & {
  is_default: boolean;
  delete_after: string | null;
};

export function listGameProfiles(): Promise<ApiResponse<{ profiles: ManagedProfile[] }>> {
  return request(buildServiceUrl(BackendUrl, `${PLAYER_BASE}/profiles`), { cache: 'no-store' });
}

export function scheduleProfileDeletion(profileId: string): Promise<ApiResponse<ManagedProfile>> {
  return request(buildServiceUrl(BackendUrl, `${PLAYER_BASE}/profiles/${encodeURIComponent(profileId)}`), {
    method: 'DELETE',
  });
}

export function restoreGameProfile(profileId: string): Promise<ApiResponse<ManagedProfile>> {
  return request(buildServiceUrl(BackendUrl, `${PLAYER_BASE}/profiles/${encodeURIComponent(profileId)}/restore`), {
    method: 'POST',
  });
}
