import { useEffect, useRef, useState } from 'react';
import { useI18n } from './i18n';
import { UiIcon } from './UiIcon';

export default function AttachmentPreview({
  filename,
  contentType,
  loadBlob,
}: {
  filename: string;
  contentType: string;
  loadBlob: () => Promise<Blob>;
}) {
  const { t: tr } = useI18n();
  const isImage = contentType.toLowerCase().startsWith('image/');
  const [url, setUrl] = useState<string | null>(null);
  const [failed, setFailed] = useState(false);
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const blobRef = useRef<Blob | null>(null);

  useEffect(() => {
    if (!isImage) return;
    let cancelled = false;
    let objectUrl: string | null = null;
    loadBlob()
      .then((blob) => {
        if (cancelled) return;
        blobRef.current = blob;
        objectUrl = URL.createObjectURL(blob);
        setUrl(objectUrl);
        setFailed(false);
      })
      .catch(() => {
        if (!cancelled) setFailed(true);
      });
    return () => {
      cancelled = true;
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isImage, filename]);

  async function download() {
    setBusy(true);
    try {
      const blob = blobRef.current ?? (await loadBlob());
      blobRef.current = blob;
      const objectUrl = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = objectUrl;
      a.download = filename;
      document.body.appendChild(a);
      a.click();
      a.remove();
      window.setTimeout(() => URL.revokeObjectURL(objectUrl), 1000);
    } catch {
      // ignore
    } finally {
      setBusy(false);
    }
  }

  if (isImage && !failed) {
    return (
      <>
        {url ? (
          <button type="button" className="attachment-image-btn" title={tr('Preview image')} onClick={() => setOpen(true)}>
            <img className="attachment-image" src={url} alt={filename} loading="lazy" />
          </button>
        ) : (
          <span className="attachment-chip attachment-loading">
            <UiIcon name="paperclip" size={13} /> {filename} …
          </span>
        )}
        {open && url && (
          <div className="modal-backdrop image-lightbox" onClick={() => setOpen(false)}>
            <div className="image-lightbox-inner" onClick={(e) => e.stopPropagation()}>
              <img className="image-lightbox-img" src={url} alt={filename} />
              <div className="image-lightbox-bar">
                <span className="image-lightbox-name">{filename}</span>
                <button type="button" className="primary small" disabled={busy} onClick={download}>
                  <UiIcon name="paperclip" size={13} /> {tr('Download')}
                </button>
                <button type="button" className="secondary small" onClick={() => setOpen(false)}>
                  {tr('Close')}
                </button>
              </div>
            </div>
          </div>
        )}
      </>
    );
  }

  return (
    <button type="button" className="attachment-chip" title={tr('Download attachment')} disabled={busy} onClick={download}>
      <UiIcon name="paperclip" size={13} /> {filename}
    </button>
  );
}
