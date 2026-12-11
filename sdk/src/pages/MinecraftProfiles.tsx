import { useEffect, useState } from 'react';
import { Alert, Card, Chip, CircularProgress, List, ListItem, ListItemText, Stack, Typography } from '@mui/material';
import { Navigate } from 'react-router-dom';
import { getGameProfile } from '../api/user';
import { fetchUserTextures, type TextureProfile } from '../api/texture';
import { useSdkTranslation } from '../hooks/useSdkTranslation';
import { getAuthToken } from '../utils/proxy';

async function loadProfiles(): Promise<TextureProfile[] | null> {
  const current = await getGameProfile();
  if (!current.success || !current.data) return null;
  if (!current.data.profile) return [];

  const response = await fetchUserTextures();
  return response.success ? response.data?.profiles ?? null : null;
}

export default function MinecraftProfiles() {
  const { t } = useSdkTranslation();
  const signedIn = Boolean(getAuthToken());
  const [profiles, setProfiles] = useState<TextureProfile[] | null>();

  useEffect(() => {
    if (!signedIn) return;

    let active = true;
    void loadProfiles().then((result) => {
      if (active) setProfiles(result);
    });
    return () => {
      active = false;
    };
  }, [signedIn]);

  if (!signedIn) return <Navigate to="/login" replace />;
  if (profiles === undefined) return <CircularProgress aria-label={t('common.loading')} />;

  return (
    <Stack spacing={2} sx={{ my: 3 }}>
      <Typography component="h1" variant="h5">{t('minecraftProfiles.title')}</Typography>
      {profiles === null ? (
        <Alert severity="error">{t('minecraftProfiles.loadFailed')}</Alert>
      ) : profiles.length === 0 ? (
        <Typography color="text.secondary">{t('minecraftProfiles.empty')}</Typography>
      ) : (
        <Card variant="outlined">
          <List disablePadding>
            {profiles.map((profile, index) => (
              <ListItem key={profile.id} divider={index < profiles.length - 1} sx={{ gap: 2 }}>
                <ListItemText primary={profile.name} secondary={profile.id} sx={{ overflowWrap: 'anywhere' }} />
                {profile.is_default && <Chip label={t('minecraftProfiles.default')} size="small" />}
              </ListItem>
            ))}
          </List>
        </Card>
      )}
    </Stack>
  );
}
