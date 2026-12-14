import { useState, type FormEvent } from 'react';
import {
  Alert,
  Button,
  FormControl,
  FormControlLabel,
  Radio,
  RadioGroup,
  Stack,
  TextField,
  Typography,
} from '@mui/material';

import { useSdkTranslation } from '../hooks/useSdkTranslation';
import {
  createGameProfile,
  type ProfileCreationMode,
} from '../api/user';

export default function ProfileCreationContent({
  hasProfiles,
  onCreated,
  onCancel,
}: {
  hasProfiles: boolean;
  onCreated: () => void;
  onCancel: () => void;
}) {
  const { t } = useSdkTranslation();
  const [mode, setMode] = useState<ProfileCreationMode>('random');
  const [uuid, setUuid] = useState('');
  const [username, setUsername] = useState('');
  const [name, setName] = useState('');
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const handleCreate = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setSaving(true);
    setError(null);
    try {
      const input = mode === 'custom'
        ? { mode, uuid, name: name.trim() }
        : mode === 'mojang'
          ? { mode, username: username.trim() }
          : { mode, name: name.trim() };
      const response = await createGameProfile(input);
      if (response.success && response.data) {
        onCreated();
      } else {
        setError(response.message || t('profileCreation.createFailed'));
      }
    } catch {
      setError(t('profileCreation.createFailed'));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Stack component="form" onSubmit={handleCreate} spacing={2}>
      <Typography variant="body2" color="text.secondary">
        {t('profileCreation.description')}
      </Typography>
      {error && <Alert severity="error" onClose={() => setError(null)}>{error}</Alert>}
      <FormControl>
        <RadioGroup
          value={mode}
          onChange={(event) => setMode(event.target.value as ProfileCreationMode)}
        >
          <FormControlLabel value="random" control={<Radio />} label={t('profileCreation.random')} />
          <FormControlLabel value="custom" control={<Radio />} label={t('profileCreation.custom')} />
          <FormControlLabel value="mojang" control={<Radio />} label={t('profileCreation.mojang')} />
        </RadioGroup>
      </FormControl>
      {mode !== 'mojang' && (
        <TextField
          label={t('profileCreation.name')}
          value={name}
          onChange={(event) => setName(event.target.value)}
          required={hasProfiles}
          helperText={!hasProfiles ? t('profileCreation.defaultNameHint') : undefined}
          slotProps={{ htmlInput: { maxLength: 16, autoComplete: 'off' } }}
          fullWidth
        />
      )}
      {mode === 'custom' && (
        <TextField
          label={t('profileCreation.uuid')}
          value={uuid}
          onChange={(event) => setUuid(event.target.value)}
          placeholder="00000000000000000000000000000000"
          helperText={t('profileCreation.customHint')}
          inputProps={{ maxLength: 36, autoComplete: 'off' }}
          fullWidth
        />
      )}
      {mode === 'mojang' && (
        <TextField
          label={t('profileCreation.mojangUsername')}
          value={username}
          onChange={(event) => setUsername(event.target.value)}
          helperText={t('profileCreation.mojangHint')}
          inputProps={{ maxLength: 16, autoComplete: 'off' }}
          fullWidth
        />
      )}
      <Stack direction="row" spacing={1} justifyContent="flex-end">
        <Button onClick={onCancel} disabled={saving}>{t('common.cancel')}</Button>
        <Button
          variant="contained"
          type="submit"
          disabled={saving || (hasProfiles && mode !== 'mojang' && !name.trim())
            || (mode === 'custom' && !uuid.trim()) || (mode === 'mojang' && !username.trim())}
        >
          {saving ? t('profileCreation.creating') : t('profileCreation.create')}
        </Button>
      </Stack>
    </Stack>
  );
}
