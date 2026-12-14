import { useState, useEffect, Suspense, lazy } from 'react';
import { Box, Typography, Alert, Switch, FormControlLabel, Stack, Chip } from '@mui/material';
import ContentCopyIcon from '@mui/icons-material/ContentCopy';
import CheckIcon from '@mui/icons-material/Check';

import { useSdkTranslation } from '../hooks/useSdkTranslation';
import { gameProfileEvents, getPlayerInfo, enableMojangBind, disableMojangBind, enableSkinSync, disableSkinSync } from '../api/user';
import { mojangTextureUrl, fetchMojangProfile } from '../api/texture';
import { getAccountSession, getMbeEnabled, setMbeEnabled, dataCache, readAccountData, writeAccountData } from '../utils/proxy';

const SkinViewer3D = lazy(() => import('../components/SkinViewer3D'));

interface MojangBinding {
  mbe: boolean;
  uuid: string | null;
  skinSync?: boolean;
}

const BINDING_KEY = 'mojangBinding';

export interface MojangBindContentProps {
  hideHeader?: boolean;
}

export default function MojangBindContent({ hideHeader = false }: MojangBindContentProps) {
  const { t } = useSdkTranslation();
  const [binding, setBinding] = useState(() => getAccountSession() ? readAccountData<MojangBinding>(BINDING_KEY) : null);
  const mbeEnabled = binding?.mbe ?? getMbeEnabled() ?? false;
  const mojangUuid = binding?.uuid;
  const [mbeLoading, setMbeLoading] = useState(false);
  const [mbeError, setMbeError] = useState<string | null>(null);
  const skinSyncEnabled = binding?.skinSync ?? true;
  const [skinSyncLoading, setSkinSyncLoading] = useState(false);
  const [skinSyncError, setSkinSyncError] = useState<string | null>(null);
  const [mojangProfile, setMojangProfile] = useState(dataCache.getMojangProfile);
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    const session = getAccountSession();
    if (!session) return;
    let version = 0;
    const refresh = async () => {
      const current = ++version;
      const response = await getPlayerInfo();
      if (current !== version || session !== getAccountSession()) return;
      if (response.success && response.data) {
        const info = response.data;
        const next = { mbe: Boolean(info.mbe), uuid: info.mojang_uuid || null, skinSync: info.skin_sync };
        writeAccountData(BINDING_KEY, next);
        setBinding(next);
      } else if (!readAccountData(BINDING_KEY)) {
        setMbeError(response.message || t('common.serverError'));
      }
    };
    void refresh();
    const onChange = () => { void refresh(); };
    gameProfileEvents.addEventListener('changed', onChange);
    return () => {
      version++;
      gameProfileEvents.removeEventListener('changed', onChange);
    };
  }, [t]);

  useEffect(() => {
    const session = getAccountSession();
    if (!session || !mojangUuid) return;
    let active = true;
    void fetchMojangProfile(mojangUuid).then((profile) => {
      if (!active || session !== getAccountSession() || !profile) return;
      setMojangProfile(profile);
      dataCache.setMojangProfile(profile);
    }).catch(() => { /* Keep the cached profile on a failed refresh. */ });
    return () => { active = false; };
  }, [mojangUuid]);

  const handleCopyUuid = async () => {
    if (!mojangUuid) return;
    await navigator.clipboard.writeText(mojangUuid);
    setCopied(true);
    setTimeout(() => setCopied(false), 1500);
  };

  const handleToggleMbe = async () => {
    setMbeLoading(true);
    setMbeError(null);

    try {
      const resp = mbeEnabled
        ? await disableMojangBind()
        : await enableMojangBind();

      if (resp.success && resp.data) {
        const next = { mbe: Boolean(resp.data.mbe), uuid: resp.data.mojang_uuid || null, skinSync: resp.data.skin_sync };
        writeAccountData(BINDING_KEY, next);
        setBinding(next);
        setMbeEnabled(next.mbe);
      } else {
        setMbeError(resp.message || t('mojangBind.operationFailed'));
      }
    } catch {
      setMbeError(t('common.serverError'));
    } finally {
      setMbeLoading(false);
    }
  };

  const handleToggleSkinSync = async () => {
    setSkinSyncLoading(true);
    setSkinSyncError(null);

    try {
      const resp = skinSyncEnabled ? await disableSkinSync() : await enableSkinSync();

      if (resp.success && resp.data) {
        const next = { mbe: Boolean(resp.data.mbe), uuid: resp.data.mojang_uuid || null, skinSync: resp.data.skin_sync ?? !skinSyncEnabled };
        writeAccountData(BINDING_KEY, next);
        setBinding(next);
      } else {
        setSkinSyncError(resp.message || t('mojangBind.operationFailed'));
      }
    } catch {
      setSkinSyncError(t('common.serverError'));
    } finally {
      setSkinSyncLoading(false);
    }
  };

  if (!binding && !mbeError) return null;

  const currentMojangProfile = mojangProfile?.id.replace(/-/g, '') === mojangUuid?.replace(/-/g, '')
    ? mojangProfile
    : null;

  return (
    <Box sx={{ display: 'flex', flexDirection: 'column', gap: 3 }}>
      <Box sx={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
        <Box sx={{ flex: 1, mr: 2 }}>
          {!hideHeader && (
            <Typography variant="h6" gutterBottom>
              {t('mojangBind.title')}
            </Typography>
          )}
          <Typography variant="body2" color="text.secondary">
            {mbeEnabled
              ? t('mojangBind.subtitleEnabled')
              : t('mojangBind.subtitleDisabled')
            }
          </Typography>
          {mbeError && (
            <Alert severity="error" sx={{ mt: 1 }} onClose={() => setMbeError(null)}>
              {mbeError}
            </Alert>
          )}
        </Box>
        <FormControlLabel
          control={
            <Switch
              checked={mbeEnabled}
              onChange={handleToggleMbe}
              disabled={mbeLoading || !binding}
            />
          }
          label={mbeLoading ? '...' : mbeEnabled ? t('mojangBind.on') : t('mojangBind.off')}
        />
      </Box>

      <Box sx={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
        <Box sx={{ flex: 1, mr: 2 }}>
          <Typography variant="subtitle1">{t('mojangBind.skinSyncTitle')}</Typography>
          <Typography variant="body2" color="text.secondary">
            {skinSyncEnabled
              ? t('mojangBind.skinSyncSubtitleOn')
              : t('mojangBind.skinSyncSubtitleOff')
            }
          </Typography>
          {skinSyncError && (
            <Alert severity="error" sx={{ mt: 1 }} onClose={() => setSkinSyncError(null)}>
              {skinSyncError}
            </Alert>
          )}
        </Box>
        <FormControlLabel
          control={
            <Switch
              checked={skinSyncEnabled}
              onChange={handleToggleSkinSync}
              disabled={skinSyncLoading}
            />
          }
          label={skinSyncLoading ? '...' : skinSyncEnabled ? t('mojangBind.on') : t('mojangBind.off')}
        />
      </Box>

      {mojangUuid && (
        <Box>
          <Typography variant="h6" gutterBottom>
            {t('mojangBind.boundAccount')}
          </Typography>
          <Box sx={{ display: 'flex', alignItems: 'center', gap: 1, mb: 2 }}>
            <Typography variant="body2" color="text.secondary">
              {t('mojangBind.uuidLabel')}
            </Typography>
            <Chip
              label={mojangUuid}
              size="small"
              sx={{ fontFamily: 'monospace' }}
            />
            <Box
              component="span"
              onClick={handleCopyUuid}
              sx={{ cursor: 'pointer', display: 'inline-flex', color: 'action.active' }}
            >
              {copied ? <CheckIcon fontSize="small" /> : <ContentCopyIcon fontSize="small" />}
            </Box>
          </Box>

          <Box sx={{ display: 'flex', gap: 3, flexWrap: 'wrap' }}>
            <Box>
              <Typography variant="subtitle2" color="text.secondary" gutterBottom>
                {t('mojangBind.skinPreview')}
              </Typography>
              <Suspense fallback={null}>
                <SkinViewer3D
                  skinUrl={mojangTextureUrl(mojangUuid, 'skin')}
                  capeUrl={mojangTextureUrl(mojangUuid, 'cape')}
                  width={200}
                  height={400}
                />
              </Suspense>
            </Box>
            <Box sx={{ flex: 1, minWidth: 200 }}>
              <Typography variant="subtitle2" color="text.secondary" gutterBottom>
                {t('mojangBind.playerInfo')}
              </Typography>
              <Stack spacing={1}>
                <Box>
                  <Typography variant="caption" color="text.secondary">{t('mojangBind.name')}</Typography>
                  <Typography variant="body1">{currentMojangProfile?.name ?? '—'}</Typography>
                </Box>
                <Box>
                  <Typography variant="caption" color="text.secondary">{t('mojangBind.uuid')}</Typography>
                  <Typography variant="body1" sx={{ fontFamily: 'monospace', wordBreak: 'break-all' }}>
                    {currentMojangProfile?.id ?? mojangUuid}
                  </Typography>
                </Box>
                {currentMojangProfile?.has_cape && (
                  <Alert severity="info">{t('mojangBind.capeAvailable')}</Alert>
                )}
              </Stack>
            </Box>
          </Box>
        </Box>
      )}
    </Box>
  );
}
