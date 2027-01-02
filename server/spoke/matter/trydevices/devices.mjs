// Matter devices to try the driver with, made by a different implementation: https://github.com/matter-js/matter.js
// node devices.mjs [plug|sensors|lock|bridge|shared|hub ...], with MATTER_STORAGE_PATH set. Each line on stdin is {"node","part","set"}, or {"node","add"} for one more behind the bridge.
import { ServerNode, Endpoint, Logger, VendorId } from '@matter/main';
import { OnOffPlugInUnitDevice } from '@matter/main/devices/on-off-plug-in-unit';
import { ContactSensorDevice } from '@matter/main/devices/contact-sensor';
import { TemperatureSensorDevice } from '@matter/main/devices/temperature-sensor';
import { HumiditySensorDevice } from '@matter/main/devices/humidity-sensor';
import { LightSensorDevice } from '@matter/main/devices/light-sensor';
import { WaterLeakDetectorDevice } from '@matter/main/devices/water-leak-detector';
import { DoorLockDevice } from '@matter/main/devices/door-lock';
import { DimmableLightDevice } from '@matter/main/devices/dimmable-light';
import { WindowCoveringDevice } from '@matter/main/devices/window-covering';
import { WindowCoveringServer } from '@matter/main/behaviors/window-covering';
import { AggregatorEndpoint } from '@matter/main/endpoints/aggregator';
import { BridgedDeviceBasicInformationServer } from '@matter/main/behaviors/bridged-device-basic-information';
import readline from 'node:readline';

Logger.level = process.env.LOG || 'error';
const all = { plug: [5610, 20202021, 3840], sensors: [5611, 20202022, 1000], lock: [5612, 20202023, 2000], bridge: [5613, 20202024, 300], shared: [5614, 20202025, 2500], hub: [5615, 20202026, 3100], levels: [5616, 20202027, 3200] };
const nodes = {};
const behind = i => [(i % 2 ? ContactSensorDevice : OnOffPlugInUnitDevice).with(BridgedDeviceBasicInformationServer),
  { bridgedDeviceBasicInformation: { nodeLabel: `Thing ${i}`, vendorName: 'Maker', productName: 'P', productLabel: 'p', serialNumber: `n${i}`, uniqueId: `b${i}`, reachable: true } }];
// a roller shade and an awning, which is no curtain
const covering = type => [WindowCoveringDevice.with(WindowCoveringServer.with('Lift', 'PositionAwareLift')), { windowCovering: { type, currentPositionLiftPercent100ths: 0, targetPositionLiftPercent100ths: 0 } }];
const parts = {
  levels: { lamp: [DimmableLightDevice, { levelControl: { currentLevel: 254 } }], shade: covering(0), awning: covering(5) },
  plug: { plug: [OnOffPlugInUnitDevice, {}] },
  shared: { plug: [OnOffPlugInUnitDevice, {}] },
  hub: { plug: [OnOffPlugInUnitDevice, {}] },
  sensors: {
    door: [ContactSensorDevice, { booleanState: { stateValue: true } }], temp: [TemperatureSensorDevice, { temperatureMeasurement: { measuredValue: -1250 } }],
    hum: [HumiditySensorDevice, { relativeHumidityMeasurement: { measuredValue: 6100 } }], lux: [LightSensorDevice, { illuminanceMeasurement: { measuredValue: 20001 } }],
    leak: [WaterLeakDetectorDevice, { booleanState: { stateValue: false } }],
  },
  lock: { lock: [DoorLockDevice, { doorLock: { lockState: 1, lockType: 0, actuatorEnabled: true, operatingMode: 0 } }] },
  bridge: Object.fromEntries(Array.from({ length: 12 }, (_, i) => [`b${i}`, behind(i)])),
};
await Promise.all(process.argv.slice(2).map(async kind => {
  const [port, passcode, discriminator] = all[kind];
  const node = await ServerNode.create({ id: kind, network: { port }, commissioning: { passcode, discriminator }, productDescription: { name: kind, deviceType: 0x10a },
    basicInformation: { vendorName: 'Maker', vendorId: VendorId(0xfff1), nodeLabel: kind === 'plug' ? 'Ổ cắm máy giặt' : '', productName: kind, productLabel: kind, productId: 0x8000, serialNumber: kind, uniqueId: kind } });
  let home = node;
  if (kind === 'bridge') await node.add(home = new Endpoint(AggregatorEndpoint, { id: 'home' }));
  nodes[kind] = { home, parts: {} };
  for (const [id, [type, state]] of Object.entries(parts[kind])) await home.add(nodes[kind].parts[id] = new Endpoint(type, { id, ...state }));
  nodes[kind].parts.plug?.events.onOff.onOff$Changed.on(on => console.log(`${kind} ${on}`));
  const { lamp, shade } = nodes[kind].parts;
  lamp?.events.levelControl.currentLevel$Changed.on(level => console.log(`lamp ${level}`));
  shade?.events.windowCovering.currentPositionLiftPercent100ths$Changed.on(at => console.log(`shade ${at}`));
  node.lifecycle.decommissioned.on(() => console.log(`${kind} free`));
  await node.start();
  console.log(`ready ${kind} ${node.state.commissioning.pairingCodes.manualPairingCode}`);
}));
readline.createInterface({ input: process.stdin }).on('line', async line => {
  const { node, part, set, add } = JSON.parse(line);
  if (set) await nodes[node].parts[part].set(set);
  if (add) { const [type, state] = behind(add); await nodes[node].home.add(new Endpoint(type, { id: `b${add}`, ...state })); }
}).on('close', () => process.exit(0));
