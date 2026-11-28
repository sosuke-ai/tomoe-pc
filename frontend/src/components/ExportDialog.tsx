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
  resend_warning?: string; // what sending it there again does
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
  const [sendResult, setSendResult] = useState<{ ok: boolean; text: string } | null>(null);

  useEffect(() => {
    window.go.backend.App.ListPublishers(sessionId)
      .then(list => setPublishers(list || []))
      .catch(() => setPublishers([]));
  }, [sessionId]);

  async function handleSend(name: string) {
    setSending(name);
    setSendResult(null);
    try {
      const text = await window.go.backend.App.PublishSession(sessionId, name);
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
                  disabled={sending !== null}
                  onClick={() => handleSend(p.name)}
                  title={p.sent_at
                    ? `Sent ${new Date(p.sent_at).toLocaleString()}; sending again replaces that copy`
                    : 'Not sent there yet'}
                >
                  {sending === p.name ? `Sending to ${p.name}...` : `${p.sent_at ? 'Resend' : 'Send'} to ${p.name}`}
                </button>
              ))}
            </div>
            {publishers.some(p => p.resend_warning) && (
              // Wraps within the dialog rather than widening it.
              <div style={{ width: 0, minWidth: '100%', fontSize: 11, color: 'var(--text-dim)', marginTop: 6 }}>
                {publishers.find(p => p.resend_warning)?.resend_warning}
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
