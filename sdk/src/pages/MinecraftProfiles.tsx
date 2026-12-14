import { useCallback, useEffect, useState } from 'react';
import {
  Alert, Button, Card, Chip, Dialog, DialogActions, DialogContent, DialogTitle,
  List, ListItem, ListItemText, Stack, Typography,
} from '@mui/material';
import { Navigate, useLocation } from 'react-router-dom';
import {
  gameProfileEvents, listGameProfiles, restoreGameProfile, scheduleProfileDeletion, setDefaultProfile, type ManagedProfile,
} from '../api/user';
import ProfileCreationContent from '../components/ProfileCreationContent';
import TextureManagementContent from '../components/TextureManagementContent';
import { useSdkTranslation } from '../hooks/useSdkTranslation';
import { getAccountSession, readAccountData, writeAccountData } from '../utils/proxy';

export default function MinecraftProfiles() {
  const { t, i18n } = useSdkTranslation();
  const { pathname } = useLocation();
  const session = getAccountSession();
  const signedIn = Boolean(session);
  const isStandaloneRoute = pathname.replace(/\/$/, '') === '/minecraft-profiles';
  const cacheKey = 'minecraftProfiles';
  const [profiles, setProfiles] = useState<ManagedProfile[] | null | undefined>(
    () => session ? readAccountData<ManagedProfile[]>(cacheKey) ?? undefined : undefined,
  );
  const [revision, setRevision] = useState(0);
  const [creating, setCreating] = useState(false);
  const [working, setWorking] = useState(false);
  const [assetsProfile, setAssetsProfile] = useState<ManagedProfile | null>(null);
  const [deleting, setDeleting] = useState<ManagedProfile | null>(null);
  const [deleteError, setDeleteError] = useState('');
  const [error, setError] = useState('');

  const reload = useCallback(() => setRevision((value) => value + 1), []);

  useEffect(() => {
    if (!signedIn || isStandaloneRoute) return;

    let active = true;
    void listGameProfiles()
      .then((result) => {
        if (!active || session !== getAccountSession()) return;
        if (result.success && result.data) {
          const next = result.data.profiles.map(({ id, name, is_default, delete_after }) => ({
            id, name, is_default, delete_after,
          }));
          writeAccountData(cacheKey, next);
          setProfiles(next);
        } else {
          setProfiles((cached) => cached ?? null);
        }
      });
    return () => {
      active = false;
    };
  }, [session, signedIn, isStandaloneRoute, revision]);

  async function updateProfile(id: string, action: 'default' | 'delete' | 'restore') {
    setWorking(true);
    setError('');
    setDeleteError('');
    const setActionError = action === 'delete' ? setDeleteError : setError;
    const update = { default: setDefaultProfile, delete: scheduleProfileDeletion, restore: restoreGameProfile }[action];
    try {
      const response = await update(id);
      if (response.success) {
        setDeleting(null);
        gameProfileEvents.dispatchEvent(new Event('changed'));
      } else {
        setActionError(response.code === 'profile_deletion_expired'
          ? t('minecraftProfiles.recoveryExpired')
          : response.message || t('minecraftProfiles.updateFailed'));
      }
      reload();
    } catch {
      setActionError(t('minecraftProfiles.updateFailed'));
    } finally {
      setWorking(false);
    }
  }

  function closeDelete() {
    if (!working) setDeleting(null);
  }

  const deadlineFormat = new Intl.DateTimeFormat(i18n.resolvedLanguage, {
    dateStyle: 'medium', timeStyle: 'short',
  });

  if (isStandaloneRoute) {
    return <Navigate to={signedIn ? '/dash?tab=%2Fminecraft-profiles' : '/login'} replace />;
  }
  if (!signedIn) return null;
  if (profiles === undefined) return null;

  return (
    <Stack spacing={2}>
      {error && <Alert severity="error" onClose={() => setError('')}>{error}</Alert>}
      {profiles === null ? (
        <Alert severity="error" action={<Button onClick={reload}>{t('minecraftProfiles.retry')}</Button>}>
          {t('minecraftProfiles.loadFailed')}
        </Alert>
      ) : (
        <>
          <Button variant="contained" onClick={() => setCreating(true)} sx={{ alignSelf: 'start' }}>
            {t('profileCreation.create')}
          </Button>
          {profiles.length === 0 ? (
            <Typography color="text.secondary">{t('minecraftProfiles.empty')}</Typography>
          ) : (
            <Card variant="outlined">
              <List disablePadding>
                {profiles.map((profile, index) => {
                  const deadline = profile.delete_after ? new Date(profile.delete_after) : null;
                  const expired = deadline !== null && deadline.getTime() <= Date.now();
                  return (
                    <ListItem key={profile.id} divider={index < profiles.length - 1} sx={{ gap: 2, flexWrap: 'wrap' }}>
                      <ListItemText
                        primary={profile.name}
                        secondary={profile.id}
                        sx={{ overflowWrap: 'anywhere' }}
                      />
                      {deadline ? (
                        <Stack spacing={0.5} alignItems="flex-end">
                          <Typography variant="body2" color="text.secondary">
                            {expired
                              ? t('minecraftProfiles.recoveryExpired')
                              : t('minecraftProfiles.deletionDeadline', { deadline: deadlineFormat.format(deadline) })}
                          </Typography>
                          {!expired && (
                            <Button disabled={working} onClick={() => void updateProfile(profile.id, 'restore')}>
                              {t('minecraftProfiles.restore')}
                            </Button>
                          )}
                        </Stack>
                      ) : (
                        <Stack direction="row" spacing={1} useFlexGap sx={{ alignItems: 'center', flexWrap: 'wrap' }}>
                          {profile.is_default ? (
                            <Chip label={t('minecraftProfiles.default')} size="small" />
                          ) : (
                            <Button disabled={working} onClick={() => void updateProfile(profile.id, 'default')}>
                              {t('minecraftProfiles.setDefault')}
                            </Button>
                          )}
                          <Button disabled={working} onClick={() => setAssetsProfile(profile)}>
                            {t('profile.skinCapeTitle')}
                          </Button>
                          <Button color="error" disabled={working} onClick={() => {
                            setDeleteError('');
                            setDeleting(profile);
                          }}>
                            {t('common.delete')}
                          </Button>
                        </Stack>
                      )}
                    </ListItem>
                  );
                })}
              </List>
            </Card>
          )}
          <Dialog open={creating} onClose={() => setCreating(false)} fullWidth maxWidth="sm">
            <DialogTitle>{t('profileCreation.title')}</DialogTitle>
            <DialogContent>
              <ProfileCreationContent
                hasProfiles={profiles.length > 0}
                onCancel={() => setCreating(false)}
                onCreated={() => {
                  setCreating(false);
                  gameProfileEvents.dispatchEvent(new Event('changed'));
                  reload();
                }}
              />
            </DialogContent>
          </Dialog>
          <Dialog open={assetsProfile !== null} onClose={() => setAssetsProfile(null)} fullWidth maxWidth="md">
            <DialogTitle>{assetsProfile?.name} · {t('profile.skinCapeTitle')}</DialogTitle>
            <DialogContent>
              {assetsProfile && <TextureManagementContent hideHeader profileId={assetsProfile.id} />}
            </DialogContent>
            <DialogActions>
              <Button onClick={() => setAssetsProfile(null)}>{t('common.close')}</Button>
            </DialogActions>
          </Dialog>
          <Dialog open={deleting !== null} onClose={closeDelete} fullWidth maxWidth="sm">
            <DialogTitle>{t('minecraftProfiles.deleteTitle', { name: deleting?.name })}</DialogTitle>
            <DialogContent>
              <Stack spacing={2}>
                <Alert severity="warning">{t('minecraftProfiles.deleteWarning')}</Alert>
                <Typography>{t('minecraftProfiles.deleteGrace')}</Typography>
                {deleteError && <Alert severity="error">{deleteError}</Alert>}
              </Stack>
            </DialogContent>
            <DialogActions>
              <Button onClick={closeDelete} disabled={working}>{t('common.cancel')}</Button>
              <Button
                variant="contained"
                color="error"
                disabled={working}
                onClick={() => { if (deleting) void updateProfile(deleting.id, 'delete'); }}
              >
                {t('minecraftProfiles.scheduleDeletion')}
              </Button>
            </DialogActions>
          </Dialog>
        </>
      )}
    </Stack>
  );
}
