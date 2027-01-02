/* eslint-disable react-refresh/only-export-components */
import type { ComponentType } from 'react'
import {
  Archive as PhArchive,
  ArrowCircleUp,
  ArrowClockwise,
  ArrowCounterClockwise,
  ArrowDown as PhArrowDown,
  ArrowDownLeft as PhArrowDownLeft,
  ArrowLeft as PhArrowLeft,
  ArrowRight as PhArrowRight,
  ArrowSquareOut,
  ArrowUp as PhArrowUp,
  ArrowUpRight as PhArrowUpRight,
  ArrowsDownUp,
  ArrowsInSimple,
  ArrowsLeftRight,
  ArrowsOutSimple,
  BellSimple,
  BookmarkSimple,
  Broadcast,
  CalendarCheck,
  CalendarDots,
  CalendarPlus as PhCalendarPlus,
  CaretDown,
  CaretLeft,
  CaretRight,
  CaretUp,
  ChartBar,
  Check as PhCheck,
  CheckCircle,
  CheckSquare as PhCheckSquare,
  Checks,
  Clock as PhClock,
  ClockCounterClockwise,
  CloudArrowDown,
  CloudArrowUp,
  Columns,
  Copy as PhCopy,
  Cpu as PhCpu,
  CreditCard,
  Crosshair,
  Database as PhDatabase,
  Desktop,
  DotsSixVertical,
  DotsThree,
  DownloadSimple,
  Eye as PhEye,
  EyeSlash,
  FileCode,
  Flag as PhFlag,
  Flame as PhFlame,
  Flask,
  FloppyDisk,
  Funnel,
  FunnelSimple,
  Gauge as PhGauge,
  GitBranch as PhGitBranch,
  GitDiff,
  GitFork as PhGitFork,
  GlobeHemisphereEast,
  HardDrives,
  Info as PhInfo,
  Key,
  Laptop as PhLaptop,
  Lightning,
  LinkSimple,
  List as PhList,
  ListChecks as PhListChecks,
  LockKey,
  MagnifyingGlass,
  MapPin as PhMapPin,
  Memory,
  Minus,
  MoonStars,
  PaperPlaneTilt,
  Path,
  Pause as PhPause,
  PauseCircle as PhPauseCircle,
  PencilSimple,
  PencilSimpleLine,
  Play as PhPlay,
  PlayCircle as PhPlayCircle,
  Plugs,
  Plus as PhPlus,
  Prohibit,
  Pulse,
  QrCode as PhQrCode,
  RocketLaunch,
  Scroll,
  ShareNetwork,
  Shield as PhShield,
  ShieldCheck as PhShieldCheck,
  ShieldSlash,
  ShieldWarning,
  SignOut,
  Sliders as PhSliders,
  SlidersHorizontal as PhSlidersHorizontal,
  Sparkle,
  SpinnerGap,
  SquaresFour,
  Stack,
  SunDim,
  Table,
  TerminalWindow,
  Trash,
  Tray,
  UploadSimple,
  User as PhUser,
  UserMinus as PhUserMinus,
  UserPlus as PhUserPlus,
  UsersThree,
  Wallet as PhWallet,
  Warning,
  WarningCircle,
  Wrench as PhWrench,
  X as PhX,
  XCircle as PhXCircle,
  type IconProps,
} from '@phosphor-icons/react'

export type ConsoleIconProps = Omit<IconProps, 'size'> & {
  size?: number | string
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
      <path
        d="M9.5 7.5H23.5L19.5 13.5H12.5L15.25 16H8.5L5.5 11.5C4.85 10.5 5.55 7.5 9.5 7.5Z"
        fill="currentColor"
      />
      <path
        d="M22.5 24.5H8.5L12.5 18.5H19.5L16.75 16H23.5L26.5 20.5C27.15 21.5 26.45 24.5 22.5 24.5Z"
        fill="currentColor"
        fillOpacity="0.72"
      />
    </svg>
  )
}

// Primary console navigation & action icons
export const IconOverview = wrap(SquaresFour, 'duotone')
export const IconNodes = wrap(HardDrives, 'duotone')
export const IconUsers = wrap(UsersThree, 'duotone')
export const IconTraffic = wrap(ArrowsDownUp, 'duotone')
export const IconAlerts = wrap(BellSimple, 'duotone')
export const IconOperations = wrap(PhListChecks, 'duotone')
export const IconSettings = wrap(PhSlidersHorizontal, 'duotone')
export const IconEmpty = wrap(Tray, 'duotone')

export const IconRefresh = wrap(ArrowClockwise, 'regular')
export const IconUpgrade = wrap(RocketLaunch, 'duotone')
export const IconDownload = wrap(CloudArrowDown, 'duotone')
export const IconCopy = wrap(PhCopy, 'regular')
export const IconExternal = wrap(PhArrowUpRight, 'regular')
export const IconSave = wrap(FloppyDisk, 'duotone')
export const IconRotate = wrap(ArrowCounterClockwise, 'regular')
export const IconSearch = wrap(MagnifyingGlass, 'regular')
export const IconStorage = wrap(PhDatabase, 'duotone')
export const IconShield = wrap(PhShieldCheck, 'duotone')
export const IconCheck = wrap(PhCheck, 'bold')
export const IconTrash = wrap(Trash, 'regular')
export const IconClock = wrap(PhClock, 'duotone')
export const IconChevronRight = wrap(CaretRight, 'bold')
export const IconChevronLeft = wrap(CaretLeft, 'bold')
export const IconChevronDown = wrap(CaretDown, 'bold')
export const IconMenu = wrap(PhList, 'regular')
export const IconSun = wrap(SunDim, 'duotone')
export const IconMoon = wrap(MoonStars, 'duotone')
export const IconLogout = wrap(SignOut, 'regular')
export const IconGlobe = wrap(GlobeHemisphereEast, 'duotone')
export const IconPulse = wrap(Pulse, 'duotone')
export const IconInfo = wrap(PhInfo, 'duotone')
export const IconArrowDown = wrap(PhArrowDown, 'bold')
export const IconArrowLeft = wrap(PhArrowLeft, 'regular')
export const IconArrowUp = wrap(PhArrowUp, 'bold')
export const IconArrowRight = wrap(PhArrowRight, 'regular')
export const IconArrowUpRight = wrap(PhArrowUpRight, 'regular')
export const IconCrosshair = wrap(Crosshair, 'duotone')
export const IconPin = wrap(PhMapPin, 'duotone')
export const IconCoins = wrap(CreditCard, 'duotone')
export const IconDesktop = wrap(Desktop, 'duotone')
export const IconPlus = wrap(PhPlus, 'bold')
export const IconUserPlus = wrap(PhUserPlus, 'duotone')

// Unified Phosphor Duotone semantic icon aliases (replacing all legacy lucide-react imports)
export const Activity = wrap(Pulse, 'duotone')
export const AlertTriangle = wrap(Warning, 'duotone')
export const Archive = wrap(PhArchive, 'duotone')
export const ArrowDown = wrap(PhArrowDown, 'bold')
export const ArrowDownLeft = wrap(PhArrowDownLeft, 'regular')
export const ArrowLeft = wrap(PhArrowLeft, 'regular')
export const ArrowLeftRight = wrap(ArrowsLeftRight, 'regular')
export const ArrowRight = wrap(PhArrowRight, 'regular')
export const ArrowUp = wrap(PhArrowUp, 'bold')
export const ArrowUpCircle = wrap(ArrowCircleUp, 'duotone')
export const ArrowUpRight = wrap(PhArrowUpRight, 'regular')
export const Ban = wrap(Prohibit, 'regular')
export const BarChart3 = wrap(ChartBar, 'duotone')
export const Bell = wrap(BellSimple, 'duotone')
export const BookmarkPlus = wrap(BookmarkSimple, 'duotone')
export const CalendarClock = wrap(CalendarCheck, 'duotone')
export const CalendarDays = wrap(CalendarDots, 'duotone')
export const CalendarPlus = wrap(PhCalendarPlus, 'duotone')
export const Check = wrap(PhCheck, 'bold')
export const CheckCheck = wrap(Checks, 'bold')
export const CheckCircle2 = wrap(CheckCircle, 'duotone')
export const CheckIcon = wrap(PhCheck, 'bold')
export const CheckSquare = wrap(PhCheckSquare, 'duotone')
export const ChevronDown = wrap(CaretDown, 'bold')
export const ChevronDownIcon = wrap(CaretDown, 'bold')
export const ChevronLeft = wrap(CaretLeft, 'bold')
export const ChevronRight = wrap(CaretRight, 'bold')
export const ChevronUp = wrap(CaretUp, 'bold')
export const CircleAlert = wrap(WarningCircle, 'duotone')
export const Clock = wrap(PhClock, 'duotone')
export const Clock3 = wrap(PhClock, 'duotone')
export const CloudDownload = wrap(CloudArrowDown, 'duotone')
export const CloudUpload = wrap(CloudArrowUp, 'duotone')
export const Columns3 = wrap(Columns, 'duotone')
export const Copy = wrap(PhCopy, 'regular')
export const Cpu = wrap(PhCpu, 'duotone')
export const Database = wrap(PhDatabase, 'duotone')
export const DatabaseZap = wrap(PhDatabase, 'duotone')
export const Download = wrap(DownloadSimple, 'regular')
export const Edit3 = wrap(PencilSimpleLine, 'duotone')
export const ExternalLink = wrap(ArrowSquareOut, 'regular')
export const Eye = wrap(PhEye, 'duotone')
export const EyeOff = wrap(EyeSlash, 'duotone')
export const FileCode2 = wrap(FileCode, 'duotone')
export const Filter = wrap(Funnel, 'duotone')
export const Flag = wrap(PhFlag, 'duotone')
export const Flame = wrap(PhFlame, 'duotone')
export const FlaskConical = wrap(Flask, 'duotone')
export const Gauge = wrap(PhGauge, 'duotone')
export const GitBranch = wrap(PhGitBranch, 'duotone')
export const GitCompareArrows = wrap(GitDiff, 'duotone')
export const GitFork = wrap(PhGitFork, 'duotone')
export const Globe = wrap(GlobeHemisphereEast, 'duotone')
export const Grid2x2 = wrap(SquaresFour, 'duotone')
export const GripVertical = wrap(DotsSixVertical, 'bold')
export const HardDrive = wrap(HardDrives, 'duotone')
export const History = wrap(ClockCounterClockwise, 'regular')
export const Info = wrap(PhInfo, 'duotone')
export const KeyRound = wrap(Key, 'duotone')
export const Laptop = wrap(PhLaptop, 'duotone')
export const Layers = wrap(Stack, 'duotone')
export const LayoutGrid = wrap(SquaresFour, 'duotone')
export const Link2 = wrap(LinkSimple, 'regular')
export const List = wrap(PhList, 'regular')
export const ListChecks = wrap(PhListChecks, 'duotone')
export const ListFilter = wrap(FunnelSimple, 'regular')
export const LoaderCircle = wrap(SpinnerGap, 'bold')
export const Lock = wrap(LockKey, 'duotone')
export const LogOut = wrap(SignOut, 'regular')
export const MapPin = wrap(PhMapPin, 'duotone')
export const Maximize2 = wrap(ArrowsOutSimple, 'regular')
export const MemoryStick = wrap(Memory, 'duotone')
export const Minimize2 = wrap(ArrowsInSimple, 'regular')
export const MinusIcon = wrap(Minus, 'bold')
export const Moon = wrap(MoonStars, 'duotone')
export const MoreHorizontal = wrap(DotsThree, 'bold')
export const Network = wrap(ShareNetwork, 'duotone')
export const Pause = wrap(PhPause, 'duotone')
export const PauseCircle = wrap(PhPauseCircle, 'duotone')
export const Pencil = wrap(PencilSimple, 'duotone')
export const Play = wrap(PhPlay, 'duotone')
export const PlayCircle = wrap(PhPlayCircle, 'duotone')
export const Plus = wrap(PhPlus, 'bold')
export const QrCode = wrap(PhQrCode, 'regular')
export const Radar = wrap(Crosshair, 'duotone')
export const Radio = wrap(Broadcast, 'duotone')
export const RefreshCw = wrap(ArrowClockwise, 'regular')
export const RotateCcw = wrap(ArrowCounterClockwise, 'regular')
export const Route = wrap(Path, 'duotone')
export const Save = wrap(FloppyDisk, 'duotone')
export const ScrollText = wrap(Scroll, 'duotone')
export const Search = wrap(MagnifyingGlass, 'regular')
export const Send = wrap(PaperPlaneTilt, 'duotone')
export const Server = wrap(HardDrives, 'duotone')
export const Settings2 = wrap(PhSliders, 'duotone')
export const Shield = wrap(PhShield, 'duotone')
export const ShieldAlert = wrap(ShieldWarning, 'duotone')
export const ShieldBan = wrap(ShieldSlash, 'duotone')
export const ShieldCheck = wrap(PhShieldCheck, 'duotone')
export const ShieldOff = wrap(ShieldSlash, 'duotone')
export const Sliders = wrap(PhSliders, 'duotone')
export const SlidersHorizontal = wrap(PhSlidersHorizontal, 'duotone')
export const Sparkles = wrap(Sparkle, 'duotone')
export const Table2 = wrap(Table, 'duotone')
export const Terminal = wrap(TerminalWindow, 'duotone')
export const Trash2 = wrap(Trash, 'regular')
export const Unplug = wrap(Plugs, 'duotone')
export const Upload = wrap(UploadSimple, 'regular')
export const User = wrap(PhUser, 'duotone')
export const UserMinus = wrap(PhUserMinus, 'duotone')
export const UserPlus = wrap(PhUserPlus, 'duotone')
export const Users = wrap(UsersThree, 'duotone')
export const Wallet = wrap(PhWallet, 'duotone')
export const Wrench = wrap(PhWrench, 'duotone')
export const X = wrap(PhX, 'bold')
export const XCircle = wrap(PhXCircle, 'duotone')
export const XIcon = wrap(PhX, 'bold')
export const Zap = wrap(Lightning, 'duotone')
