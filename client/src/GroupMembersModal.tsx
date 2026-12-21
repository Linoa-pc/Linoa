import { useCallback, useEffect, useState } from 'react';
import { Api, ApiError } from './api';
import type { DmConversation, LinoaE2EE } from './e2ee';
import { useI18n } from './i18n';
import { UiIcon } from './UiIcon';
import type { E2EEDevice } from './types';

export default function GroupMembersModal({
  api,
  manager,
  conversation,
  selfHandle,
  currentDeviceId,
  onChanged,
  showToast,
  onClose,
}: {
  api: Api;
  manager: LinoaE2EE;
  conversation: DmConversation;
  selfHandle: string;
  currentDeviceId: string;
  onChanged: () => void;
  showToast: (msg: string) => void;
  onClose: () => void;
}) {
  const { t: tr } = useI18n();
  const [handleInput, setHandleInput] = useState('');
  const [busy, setBusy] = useState<string | null>(null);
  const [devices, setDevices] = useState<Record<string, E2EEDevice[]>>({});
  const [removedDevices, setRemovedDevices] = useState<Set<string>>(new Set());

  const loadDevices = useCallback(
    async (handles: string[]) => {
      const next: Record<string, E2EEDevice[]> = {};
      await Promise.all(
        handles.map(async (handle) => {
          try {
            const res = await api.getE2EEUser(handle);
            next[handle] = res.devices ?? [];
          } catch {
            next[handle] = [];
          }
        }),
      );
      setDevices(next);
    },
    [api],
  );

  useEffect(() => {
    loadDevices(conversation.members);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [conversation.conversationId, conversation.members.join(','), loadDevices]);

  function currentHandles(): string[] {
    const snap = manager.snapshot().conversations.find((c) => c.conversationId === conversation.conversationId);
    return snap?.members ?? conversation.members;
  }

  async function addMember(e: React.FormEvent) {
    e.preventDefault();
    const raw = handleInput.trim();
    if (!raw) return;
    setBusy('add');
    try {
      await manager.addMember(conversation.conversationId, raw);
      setHandleInput('');
      onChanged();
      showToast(tr('Member added'));
      await loadDevices(currentHandles());
    } catch (err) {
      showToast(err instanceof ApiError ? err.message : err instanceof Error ? err.message : tr('Failed to add member'));
    } finally {
      setBusy(null);
    }
  }

  async function removeMember(handle: string) {
    if (!window.confirm(tr('Remove {handle} from this conversation?', { handle }))) return;
    setBusy(`member:${handle}`);
    try {
      await manager.removeMember(conversation.conversationId, handle);
      onChanged();
      showToast(tr('Member removed'));
      await loadDevices(currentHandles());
    } catch (err) {
      showToast(
        err instanceof ApiError ? err.message : err instanceof Error ? err.message : tr('Failed to remove member'),
      );
    } finally {
      setBusy(null);
    }
  }

  async function removeDevice(handle: string, device: E2EEDevice) {
    const name = device.name || device.device_id;
    if (!window.confirm(tr('Remove device {name} from this conversation?', { name }))) return;
    setBusy(`device:${handle}:${device.device_id}`);
    try {
      await manager.removeDeviceFromConversation(conversation.conversationId, handle, device.device_id);
      setRemovedDevices((cur) => new Set(cur).add(`${handle}|${device.device_id}`));
      onChanged();
      showToast(tr('Device removed from conversation'));
    } catch (err) {
      showToast(
        err instanceof ApiError ? err.message : err instanceof Error ? err.message : tr('Failed to remove device'),
      );
    } finally {
      setBusy(null);
    }
  }

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal settings-modal" role="dialog" aria-modal="true" onClick={(e) => e.stopPropagation()}>
        <h2>{tr('Conversation members')}</h2>
        <p className="modal-sub">
          <UiIcon name="lock" size={13} /> {tr('MLS epoch {epoch} · membership changes rotate group keys', { epoch: conversation.epoch })}
        </p>
        <form className="group-add-form" onSubmit={addMember}>
          <input
            value={handleInput}
            onChange={(e) => setHandleInput(e.target.value)}
            placeholder={tr('localpart@server')}
            disabled={busy !== null}
            aria-label={tr('Add member')}
          />
          <button type="submit" className="primary small" disabled={busy !== null || !handleInput.trim()}>
            <UiIcon name="plus" size={13} /> {tr('Add member')}
          </button>
        </form>
        <div className="group-members">
          {conversation.members.map((handle) => {
            const isSelf = handle === selfHandle;
            const memberDevices = (devices[handle] ?? []).filter(
              (d) => !removedDevices.has(`${handle}|${d.device_id}`),
            );
            return (
              <section className="settings-section group-member" key={handle}>
                <div className="verify-peer-head">
                  <div>
                    <div className="verify-peer-handle">
                      {handle} {isSelf && <span className="badge">{tr('you')}</span>}
                    </div>
                    <div className="verify-peer-key">
                      {tr('{count} devices in this conversation', { count: memberDevices.length })}
                    </div>
                  </div>
                  {!isSelf && (
                    <button
                      type="button"
                      className="danger small"
                      disabled={busy !== null}
                      onClick={() => removeMember(handle)}
                    >
                      {tr('Remove member')}
                    </button>
                  )}
                </div>
                <div className="verify-devices">
                  {memberDevices.map((device) => {
                    const isCurrent = isSelf && device.device_id === currentDeviceId;
                    return (
                      <div className="verify-device" key={device.device_id}>
                        <div className="verify-device-head">
                          <span className="verify-device-name">
                            {device.name || tr('Unnamed device')}
                            {isCurrent && <span className="badge">{tr('this device')}</span>}
                            {device.revoked && <span className="badge warn">{tr('revoked')}</span>}
                          </span>
                          {!isCurrent && (
                            <button
                              type="button"
                              className="secondary small"
                              disabled={busy !== null}
                              onClick={() => removeDevice(handle, device)}
                            >
                              {tr('Remove device')}
                            </button>
                          )}
                        </div>
                        <div className="verify-device-id">{device.device_id}</div>
                      </div>
                    );
                  })}
                </div>
              </section>
            );
          })}
        </div>
        <p className="field-hint">
          {tr('Removing a member or device sends an MLS remove commit. They will no longer be able to decrypt future messages.')}
        </p>
        <div className="modal-actions">
          <button type="button" className="secondary" onClick={onClose}>
            {tr('Close')}
          </button>
        </div>
      </div>
    </div>
  );
}
