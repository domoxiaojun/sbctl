export type Region = { id: string; name: string; node_count: number; online_count: number }
export type View = { lon: number; lat: number }

// Regional reference points, not inferred server positions. Unknown codes stay in the picker.
const regionViews: Readonly<Record<string, View>> = Object.freeze(Object.assign(Object.create(null), {
  sg: { lon: 103.8, lat: 1.35 }, hk: { lon: 114.15, lat: 22.32 }, jp: { lon: 137.5, lat: 36.45 },
  us: { lon: -98.5, lat: 39.8 }, de: { lon: 10.45, lat: 51.15 }, tw: { lon: 121, lat: 23.7 },
  kr: { lon: 127.8, lat: 36.3 }, gb: { lon: -2.4, lat: 54 }, uk: { lon: -2.4, lat: 54 },
  fr: { lon: 2.3, lat: 46.6 }, nl: { lon: 5.4, lat: 52.1 }, ca: { lon: -106, lat: 56 },
  au: { lon: 134, lat: -25 }, cn: { lon: 104, lat: 35 }, in: { lon: 79, lat: 22 },
  br: { lon: -52, lat: -11 }, id: { lon: 118, lat: -3 }, my: { lon: 109.2, lat: 4.2 },
  th: { lon: 101, lat: 15 }, vn: { lon: 107.5, lat: 16 }, ae: { lon: 54.2, lat: 24.4 },
}))

export const defaultView: View = { lon: 116, lat: 21 }

export function regionView(id: string): View | undefined {
  return regionViews[id.toLowerCase()]
}
