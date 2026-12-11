import { useEffect, useState } from 'react';
import { ListItemButton, ListItemIcon, ListItemText } from '@mui/material';
import SportsEsportsIcon from '@mui/icons-material/SportsEsports';
import { Link } from 'react-router-dom';
import { gameProfileEvents, getGameProfile } from '../api/user';
import { useSdkTranslation } from '../hooks/useSdkTranslation';
import { getAuthToken } from '../utils/proxy';

export default function MinecraftProfilesLink() {
  const { t } = useSdkTranslation();
  const [hasProfile, setHasProfile] = useState(false);

  useEffect(() => {
    if (!getAuthToken()) return;

    let active = true;
    const showLink = () => setHasProfile(true);
    gameProfileEvents.addEventListener('created', showLink);
    void getGameProfile().then((response) => {
      if (active && response.success && response.data?.profile) showLink();
    });

    return () => {
      active = false;
      gameProfileEvents.removeEventListener('created', showLink);
    };
  }, []);

  if (!hasProfile) return null;

  return (
    <ListItemButton component={Link} to="/minecraft-profiles" sx={{ minHeight: 48, px: 1.75, borderRadius: 999 }}>
      <ListItemIcon sx={{ minWidth: 40, color: 'text.secondary' }}>
        <SportsEsportsIcon />
      </ListItemIcon>
      <ListItemText primary={t('minecraftProfiles.title')} slotProps={{ primary: { variant: 'body2' } }} />
    </ListItemButton>
  );
}
