import type { DeviceDescription } from '../api/client';
import { t } from '../strings';

/** A device as people say it: “Firefox on Linux”, or what part of it is known. */
export function deviceName(device: DeviceDescription): string {
  return t.account.deviceName(device.browser, device.os) || t.device.unknownDevice;
}
