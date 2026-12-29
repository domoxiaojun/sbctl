/* eslint-disable react-refresh/only-export-components */
import type { ComponentType } from 'react'
import {
  ArrowClockwise,
  ArrowCounterClockwise,
  ArrowDown,
  ArrowLeft,
  ArrowRight,
  ArrowUp,
  ArrowUpRight,
  ArrowsDownUp,
  BellSimple,
  CaretDown,
  CaretLeft,
  CaretRight,
  Check,
  Clock,
  CloudArrowDown,
  Copy,
  CreditCard,
  Crosshair,
  Cube,
  Database,
  Desktop,
  FloppyDisk,
  GlobeHemisphereEast,
  HardDrives,
  Info,
  List,
  ListChecks,
  MagnifyingGlass,
  MapPin,
  MoonStars,
  Plus,
  Pulse,
  RocketLaunch,
  ShieldCheck,
  SidebarSimple,
  SignOut,
  SlidersHorizontal,
  SquaresFour,
  SunDim,
  Trash,
  UserPlus,
  UsersThree,
  type IconProps,
} from '@phosphor-icons/react'

export type ConsoleIconProps = Omit<IconProps, 'size'> & {
  size?: number
  strokeWidth?: number
}

function wrap(Icon: ComponentType<IconProps>, defaultWeight: IconProps['weight'] = 'duotone') {
  return function WrappedIcon({ size = 16, weight = defaultWeight, strokeWidth: _sw, ...rest }: ConsoleIconProps) {
    void _sw
    return <Icon size={size} weight={weight} aria-hidden="true" {...rest} />
  }
}

/** Custom sbctl bold geometric dual-route S mark (32x32) */
export function IconBrandMark({ size = 22, className }: { size?: number; className?: string }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 32 32"
      fill="none"
      xmlns="http://www.w3.org/2000/svg"
      className={className}
      aria-hidden="true"
    >
      {/* Upper interlocking geometric routing chevron */}
      <path
        d="M9.5 7.5H23.5L19.5 13.5H12.5L15.25 16H8.5L5.5 11.5C4.85 10.5 5.55 7.5 9.5 7.5Z"
        fill="currentColor"
      />
      {/* Lower interlocking geometric routing chevron (180-deg symmetry) */}
      <path
        d="M22.5 24.5H8.5L12.5 18.5H19.5L16.75 16H23.5L26.5 20.5C27.15 21.5 26.45 24.5 22.5 24.5Z"
        fill="currentColor"
        fillOpacity="0.72"
      />
    </svg>
  )
}

export const IconOverview = wrap(SquaresFour, 'duotone')
export const IconNodes = wrap(HardDrives, 'duotone')
export const IconUsers = wrap(UsersThree, 'duotone')
export const IconTraffic = wrap(ArrowsDownUp, 'duotone')
export const IconAlerts = wrap(BellSimple, 'duotone')
export const IconOperations = wrap(ListChecks, 'duotone')
export const IconSettings = wrap(SlidersHorizontal, 'duotone')
export const IconComponents = wrap(Cube, 'duotone')

export const IconRefresh = wrap(ArrowClockwise, 'regular')
export const IconUpgrade = wrap(RocketLaunch, 'duotone')
export const IconDownload = wrap(CloudArrowDown, 'duotone')
export const IconCopy = wrap(Copy, 'regular')
export const IconExternal = wrap(ArrowUpRight, 'regular')
export const IconSave = wrap(FloppyDisk, 'duotone')
export const IconRotate = wrap(ArrowCounterClockwise, 'regular')
export const IconSearch = wrap(MagnifyingGlass, 'regular')
export const IconStorage = wrap(Database, 'duotone')
export const IconShield = wrap(ShieldCheck, 'duotone')
export const IconCheck = wrap(Check, 'bold')
export const IconTrash = wrap(Trash, 'regular')
export const IconClock = wrap(Clock, 'duotone')
export const IconChevronRight = wrap(CaretRight, 'bold')
export const IconChevronLeft = wrap(CaretLeft, 'bold')
export const IconChevronDown = wrap(CaretDown, 'bold')
export const IconSidebarCollapse = wrap(SidebarSimple, 'duotone')
export const IconSidebarExpand = wrap(SidebarSimple, 'regular')
export const IconMenu = wrap(List, 'regular')
export const IconSun = wrap(SunDim, 'duotone')
export const IconMoon = wrap(MoonStars, 'duotone')
export const IconLogout = wrap(SignOut, 'regular')
export const IconGlobe = wrap(GlobeHemisphereEast, 'duotone')
export const IconPulse = wrap(Pulse, 'duotone')
export const IconInfo = wrap(Info, 'duotone')
export const IconArrowDown = wrap(ArrowDown, 'bold')
export const IconArrowLeft = wrap(ArrowLeft, 'regular')
export const IconArrowUp = wrap(ArrowUp, 'bold')
export const IconArrowRight = wrap(ArrowRight, 'regular')
export const IconArrowUpRight = wrap(ArrowUpRight, 'regular')
export const IconCrosshair = wrap(Crosshair, 'duotone')
export const IconPin = wrap(MapPin, 'duotone')
export const IconCoins = wrap(CreditCard, 'duotone')
export const IconDesktop = wrap(Desktop, 'duotone')
export const IconPlus = wrap(Plus, 'bold')
export const IconUserPlus = wrap(UserPlus, 'duotone')
