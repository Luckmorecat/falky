import type { CSSProperties } from 'react';
import './Forms.css';
import './Segmented.css';

type SegmentedButtonsProps<V extends string> = {
  label: string;
  value: V | undefined;
  options: readonly (readonly [V, string])[];
  onChange(value: V): void;
  disabled?: boolean;
  fit?: boolean;
};

/* The selected pill is a copy of the row drawn in its selected colours and clipped to one slot,
   so the background and the label change together as the clip slides. */
function pillClip(at: number, count: number) {
  const slot = `(100% - 2 * var(--seg-pad) + var(--seg-gap)) / ${count}`;
  return `inset(0 calc(var(--seg-pad) + ${count - 1 - at} * ${slot}) 0 calc(var(--seg-pad) + ${at} * ${slot}) round var(--seg-r))`;
}

export function SegmentedButtons<V extends string>({ label, value, options, onChange, disabled, fit }: SegmentedButtonsProps<V>) {
  const at = options.findIndex(([v]) => v === value);
  const pill: CSSProperties | undefined = at < 0 ? undefined : { clipPath: pillClip(at, options.length) };
  return (
    <div className={fit ? 'seg fit' : 'seg'} role="group" aria-label={label}>
      {options.map(([v, text]) => <button key={v} type="button" disabled={disabled} aria-pressed={v === value} onClick={() => onChange(v)}>{text}</button>)}
      <div className="seg-pill" aria-hidden="true" inert data-empty={at < 0 || undefined} style={pill}>
        {options.map(([v, text]) => <button key={v} type="button" tabIndex={-1} disabled={disabled}>{text}</button>)}
      </div>
    </div>
  );
}

type SegmentedProps<V extends string> = Omit<SegmentedButtonsProps<V>, 'value' | 'fit'> & { value: V };

export function Segmented<V extends string>(props: SegmentedProps<V>) {
  return (
    <div className="setrow">
      <span>{props.label}</span>
      <SegmentedButtons {...props} />
    </div>
  );
}
