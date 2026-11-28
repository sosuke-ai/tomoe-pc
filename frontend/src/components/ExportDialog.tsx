import { useEffect, useState } from 'react';

interface Props {
  sessionId: string;
  onClose: () => void;
}

// A publisher set up in config.toml (backend.PublisherView).
interface PublisherView {
  name: string;
  auto: boolean;
  sent_at?: string; // when this session was last sent there
  url?: string;
  changed?: boolean; // sent there, and changed since
  resend_warning?: string; // what replacing that copy does
}

const formats = [
  { id: 'markdown', label: 'Markdown (.md)', desc: 'Formatted text with speaker labels' },
  { id: 'text', label: 'Plain Text (.txt)', desc: 'Simple text format' },
  { id: 'srt', label: 'SRT Subtitles (.srt)', desc: 'Standard subtitle format' },
  { id: 'vtt', label: 'WebVTT (.vtt)', desc: 'Captions with speaker voice tags, as Teams writes them' },
];

export default function ExportDialog({ sessionId, onClose }: Props) {
  const [selectedFormat, setSelectedFormat] = useState('markdown');
  const [exported, setExported] = useState(false);
  // Places set up in config.toml ([[publish]]) to send the transcript to.
  // None by default: then this dialog shows no Send buttons.
  const [publishers, setPublishers] = useState<PublisherView[]>([]);
  const [sending, setSending] = useState<string | null>(null);
  // A publisher whose earlier copy would be replaced: its warning shows
  // and Replace confirms.
  const [confirming, setConfirming] = useState<PublisherView | null>(null);
  const [sendResult, setSendResult] = useState<{ ok: boolean; text: string } | null>(null);

  useEffect(() => {
    window.go.backend.App.ListPublishers(sessionId)
      .then(list => setPublishers(list || []))
      .catch(() => setPublishers([]));
  }, [sessionId]);

  async function handleSend(p: PublisherView, replace: boolean) {
    if (p.changed && !replace) {
      setConfirming(p); // say what replacing does first
      setSendResult(null);
      return;
    }
    const name = p.name;
    setConfirming(null);
    setSending(name);
    setSendResult(null);
    try {
      const text = await window.go.backend.App.PublishSession(sessionId, name, replace);
      setSendResult({ ok: true, text: `${name}: ${text}` });
      setPublishers((await window.go.backend.App.ListPublishers(sessionId)) || []);
    } catch (e) {
      setSendResult({ ok: false, text: `${name}: not sent: ${String(e)}` });
    } finally {
      setSending(null);
    }
  }

  async function handleExport() {
    try {
      const content = await window.go.backend.App.ExportSession(sessionId, selectedFormat);
      // Copy to clipboard
      await navigator.clipboard.writeText(content);
      setExported(true);
      setTimeout(() => setExported(false), 2000);
    } catch (e) {
      console.error('Export failed:', e);
    }
  }

  return (
    <div className="overlay" onClick={onClose}>
      <div className="dialog" onClick={e => e.stopPropagation()}>
        <h3>Export Session</h3>
        <div className="format-options">
          {formats.map(fmt => (
            <div
              key={fmt.id}
              className={`format-option ${selectedFormat === fmt.id ? 'selected' : ''}`}
              onClick={() => setSelectedFormat(fmt.id)}
            >
              <strong>{fmt.label}</strong>
              <div style={{ fontSize: 12, color: 'var(--text-dim)', marginTop: 2 }}>
                {fmt.desc}
              </div>
            </div>
          ))}
        </div>
        {publishers.length > 0 && (
          <div style={{ marginBottom: 12 }}>
            <div style={{ fontSize: 12, color: 'var(--text-dim)', marginBottom: 6 }}>
              Send the transcript to
            </div>
            <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
              {publishers.map(p => (
                <button
                  key={p.name}
                  className="btn btn-secondary btn-sm"
                  disabled={sending !== null || confirming !== null}
                  onClick={() => handleSend(p, false)}
                  title={p.sent_at
                    ? `Sent ${new Date(p.sent_at).toLocaleString()}${p.changed ? '; changed since' : '; unchanged since'}`
                    : 'Not sent there yet'}
                >
                  {sending === p.name ? `Sending to ${p.name}...` : `${p.sent_at ? 'Resend' : 'Send'} to ${p.name}`}
                </button>
              ))}
            </div>
            {confirming && (
              // Wraps within the dialog rather than widening it.
              <div style={{ width: 0, minWidth: '100%', marginTop: 6 }}>
                <div style={{ fontSize: 12, color: 'var(--text-dim)', marginBottom: 6 }}>
                  {confirming.name}: {confirming.resend_warning}
                </div>
                <div style={{ display: 'flex', gap: 8 }}>
                  <button className="btn btn-secondary btn-sm btn-danger" onClick={() => handleSend(confirming, true)}>
                    Replace
                  </button>
                  <button className="btn btn-secondary btn-sm" onClick={() => setConfirming(null)}>
                    Keep the copy sent before
                  </button>
                </div>
              </div>
            )}
            {sendResult && (
              // Wraps within the dialog rather than widening it.
              <div
                className={`tool-result ${sendResult.ok ? '' : 'tool-result-error'}`}
                style={{ width: 0, minWidth: '100%', overflowWrap: 'anywhere' }}
              >
                {sendResult.text}
              </div>
            )}
          </div>
        )}
        <div style={{ display: 'flex', gap: 8, justifyContent: 'flex-end' }}>
          <button className="btn btn-secondary" onClick={onClose}>
            Cancel
          </button>
          <button className="btn btn-primary" onClick={handleExport}>
            {exported ? 'Copied!' : 'Export & Copy'}
          </button>
        </div>
      </div>
    </div>
  );
}
