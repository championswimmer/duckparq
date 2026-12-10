interface BrandMarkProps {
  size?: "sm" | "md";
  withWordmark?: boolean;
}

export function BrandMark({ size = "sm", withWordmark = true }: BrandMarkProps) {
  const iconPx = size === "md" ? 36 : 32;
  const iconSizeClass = size === "md" ? "h-9 w-9" : "h-8 w-8";
  const textSizeClass = size === "md" ? "text-lg" : "text-base";
  const gapClass = size === "md" ? "gap-3" : "gap-2.5";

  return (
    <span className={`inline-flex items-center ${gapClass}`}>
      <img
        src="/favicon.svg"
        alt={withWordmark ? "" : "duckparq"}
        aria-hidden={withWordmark}
        className={`${iconSizeClass} shrink-0`}
        width={iconPx}
        height={iconPx}
      />
      {withWordmark && (
        <span className={`${textSizeClass} leading-none font-bold tracking-[-0.04em]`}>
          <span className="text-dp-wordmark-duck">duck</span>
          <span className="text-dp-mist">parq</span>
        </span>
      )}
    </span>
  );
}
