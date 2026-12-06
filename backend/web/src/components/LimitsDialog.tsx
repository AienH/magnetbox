import { useEffect, useState } from 'react';
import { api, describeError } from '../api';
import { parseRateInput, rateToInput } from '../utils';
import type { Limits } from '../types';
import { Button, Dialog, Field, useToast } from './ui';

interface Props {
  open: boolean;
  limits: Limits;
  onClose: () => void;
}

const EXAMPLES = '支持 500（字节/秒）、500KB/s、10MB/s、100Mbps；0 或留空表示不限速';

export function LimitsDialog({ open, limits, onClose }: Props) {
  const [down, setDown] = useState('');
  const [up, setUp] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const toast = useToast();

  useEffect(() => {
    if (!open) return;
    setDown(rateToInput(limits.download));
    setUp(rateToInput(limits.upload));
    setError('');
  }, [open, limits.download, limits.upload]);

  const save = async (next: Limits) => {
    setBusy(true);
    setError('');
    try {
      await api.setLimits(next);
      toast('限速设置已生效', 'success');
      onClose();
    } catch (e) {
      setError(describeError(e));
    } finally {
      setBusy(false);
    }
  };

  const submit = () => {
    const d = parseRateInput(down);
    const u = parseRateInput(up);
    if (d === null || u === null) {
      setError('限速值格式不正确');
      return;
    }
    void save({ download: d, upload: u });
  };

  return (
    <Dialog
      open={open}
      onClose={onClose}
      title="速度限制"
      width={480}
      footer={
        <>
          <Button variant="ghost" onClick={() => void save({ download: 0, upload: 0 })} disabled={busy}>
            恢复不限速
          </Button>
          <Button variant="primary" onClick={submit} disabled={busy}>
            保存
          </Button>
        </>
      }
    >
      <div className="stack">
        {error && <div className="alert alert-error">{error}</div>}
        <Field label="下载限速">
          <input className="input" value={down} onChange={(e) => setDown(e.target.value)} placeholder="不限速" autoComplete="off" />
        </Field>
        <Field label="上传限速" hint={EXAMPLES}>
          <input className="input" value={up} onChange={(e) => setUp(e.target.value)} placeholder="不限速" autoComplete="off" />
        </Field>
        <p className="muted small">
          限制对 BitTorrent 与 HTTP 直链下载同时生效，立即应用并持久保存，重启后仍然有效。
        </p>
      </div>
    </Dialog>
  );
}
