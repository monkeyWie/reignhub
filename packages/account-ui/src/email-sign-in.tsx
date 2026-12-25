"use client";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { Button } from "./ui";
import { KeyRound, Mail, RotateCw, Send } from "lucide-react";

const codeLength = 6;
const digits = (text: string) => text.normalize("NFKC").replace(/[^0-9]/g, "");

const domains = [
  "gmail.com",
  "qq.com",
  "163.com",
  "outlook.com",
  "icloud.com",
  "hotmail.com",
  "126.com",
  "foxmail.com",
  "yahoo.com",
  "proton.me",
];

function EmailInput({
  value,
  disabled,
  onChange,
}: {
  value: string;
  disabled: boolean;
  onChange: (value: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const [active, setActive] = useState(0);
  const list = useRef<HTMLUListElement>(null);
  const [local, suffix = "", extra] = value.split("@");
  const options =
    open && !disabled && local && extra === undefined && !/\s/.test(value)
      ? domains.filter(
          (domain) =>
            domain.startsWith(suffix.toLowerCase()) &&
            suffix.length < domain.length &&
            local.length + 1 + domain.length <= 254,
        )
      : [];
  const expanded = options.length > 0;
  function accept(address: string) {
    onChange(address);
    setOpen(false);
  }
  return (
    <div className="sign-in-address">
      <input
        id="sign-in-email"
        className="field"
        type="email"
        required
        autoComplete="email"
        autoCorrect="off"
        placeholder="name@example.com"
        disabled={disabled}
        value={value}
        role="combobox"
        aria-autocomplete="list"
        aria-expanded={expanded}
        aria-controls={expanded ? "email-options" : undefined}
        aria-activedescendant={expanded ? "email-option-" + active : undefined}
        onBlur={() => setOpen(false)}
        onChange={(e) => {
          onChange(e.target.value);
          setActive(0);
          setOpen(true);
          if (list.current) list.current.scrollTop = 0;
        }}
        onKeyDown={(e) => {
          if (!expanded || e.nativeEvent.isComposing) return;
          if (e.key === "ArrowDown" || e.key === "ArrowUp") {
            e.preventDefault();
            const i =
              (active + (e.key === "ArrowUp" ? -1 : 1) + options.length) %
              options.length;
            setActive(i);
            list.current?.children[i]?.scrollIntoView({ block: "nearest" });
          } else if (e.key === "Enter" || (e.key === "Tab" && !e.shiftKey)) {
            e.preventDefault();
            accept(local + "@" + options[active]);
          } else if (e.key === "Escape") {
            e.preventDefault();
            setOpen(false);
          }
        }}
      />
      {expanded && (
        <ul
          id="email-options"
          role="listbox"
          ref={list}
          aria-label="补全邮箱地址"
        >
          {options.map((domain, i) => {
            const address = local + "@" + domain;
            return (
              <li
                key={domain}
                role="option"
                id={"email-option-" + i}
                aria-selected={active === i}
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => accept(address)}
              >
                {address}
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}

function CodeInput({
  value,
  onChange,
  disabled,
}: {
  value: string;
  onChange: (value: string) => void;
  disabled: boolean;
}) {
  const ref = useRef<HTMLInputElement>(null);
  const [selection, setSelection] = useState([value.length, value.length]);
  useEffect(() => {
    ref.current?.focus();
  }, []);
  return (
    <div className="sign-in-code">
      {Array.from({ length: codeLength }, (_, i) => (
        <span
          key={i}
          aria-hidden="true"
          data-active={
            selection[0] === selection[1]
              ? i === Math.min(selection[0], codeLength - 1)
              : i >= selection[0] && i < selection[1]
          }
        >
          {value[i]}
        </span>
      ))}
      <input
        ref={ref}
        id="sign-in-code"
        aria-label="输入验证码"
        type="text"
        inputMode="numeric"
        autoComplete="one-time-code"
        dir="ltr"
        required
        pattern="[0-9]{6}"
        disabled={disabled}
        value={value}
        onSelect={(event) => {
          const field = event.currentTarget;
          setSelection([field.selectionStart ?? 0, field.selectionEnd ?? 0]);
        }}
        onClick={(event) => {
          const field = event.currentTarget;
          const cells = Array.from(
            field.parentElement!.querySelectorAll("span"),
          );
          const position = cells.findIndex(
            (cell) => event.clientX < cell.getBoundingClientRect().right,
          );
          const index = Math.min(
            position < 0 ? codeLength : position,
            value.length,
          );
          field.setSelectionRange(index, Math.min(index + 1, value.length));
        }}
        onPaste={(event) => {
          const pasted = digits(event.clipboardData.getData("text"));
          if (pasted.length < codeLength) return;
          event.preventDefault();
          onChange(pasted.slice(0, codeLength));
          requestAnimationFrame(() =>
            ref.current?.setSelectionRange(codeLength, codeLength),
          );
        }}
        onChange={(event) =>
          onChange(digits(event.target.value).slice(0, codeLength))
        }
      />
    </div>
  );
}

export function EmailSignIn({
  busy,
  setBusy,
  request,
  methods,
  social,
}: {
  social?: ReactNode;
  busy: boolean;
  setBusy: (value: boolean) => void;
  methods: string[];
  request: (
    action: "send" | "verify" | "password",
    email: string,
    secret: string,
  ) => Promise<void>;
}) {
  const [email, setEmail] = useState("");
  const [otp, setOtp] = useState("");
  const [password, setPassword] = useState("");
  const [step, setStep] = useState<"send" | "verify" | "password">(
    methods.includes("email") ? "send" : "password",
  );
  const [error, setError] = useState("");
  const inFlight = useRef(false);
  const [working, setWorking] = useState("");
  const validEmail =
    /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email.trim()) &&
    email.trim().length <= 254;
  function changeStep(next: typeof step) {
    setStep(next);
    setError("");
    setOtp("");
    setPassword("");
  }
  async function submit(action: typeof step, code = otp) {
    if (
      inFlight.current ||
      busy ||
      !validEmail ||
      (action === "verify" && code.length !== codeLength) ||
      (action === "password" && !password)
    )
      return;
    setError("");
    inFlight.current = true;
    setBusy(true);
    setWorking(action);
    try {
      await request(
        action,
        email.trim(),
        action === "password" ? password : code,
      );
      if (action === "send") {
        changeStep("verify");
      }
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "请求失败，请重试。");
    } finally {
      inFlight.current = false;
      setWorking("");
      setBusy(false);
    }
  }
  return (
    <form
      className="email-sign-in"
      autoCapitalize="none"
      onSubmit={(event) => {
        event.preventDefault();
        void submit(step);
      }}
    >
      <h1>{step === "verify" ? "输入验证码" : "登录 ReignHub"}</h1>
      {step === "verify" ? (
        <>
          <div className="sign-in-recipient">
            <span>{email.trim()}</span>
            <Button
              variant="ghost"
              size="small"
              disabled={busy}
              onClick={() => changeStep("send")}
            >
              更换邮箱
            </Button>
          </div>
          <CodeInput
            value={otp}
            disabled={busy}
            onChange={(value) => {
              setOtp(value);
              setError("");
              if (value.length === codeLength) void submit("verify", value);
            }}
          />
        </>
      ) : (
        <>
          <div>
            <div className="sign-in-recipient">
              <label htmlFor="sign-in-email">邮箱地址</label>
              {step === "send" && (
                <Button
                  variant="ghost"
                  size="small"
                  disabled={busy || !validEmail}
                  onClick={() => changeStep("verify")}
                >
                  已有验证码
                </Button>
              )}
            </div>
            <EmailInput
              disabled={busy}
              value={email}
              onChange={(value) => {
                setEmail(value);
                setError("");
              }}
            />
          </div>
          {step === "password" && (
            <input
              id="sign-in-password"
              className="field"
              aria-label="密码"
              placeholder="密码"
              type="password"
              required
              autoComplete="current-password"
              disabled={busy}
              value={password}
              onChange={(e) => {
                setPassword(e.target.value);
                setError("");
              }}
            />
          )}
        </>
      )}
      {error && (
        <p className="account-message" role="alert">
          {error}
        </p>
      )}
      {step === "verify" ? (
        <div className="sign-in-methods">
          {working === "verify" ? (
            <div
              className="sign-in-progress"
              role="status"
              aria-label="正在验证"
            >
              <span className="button-spinner" />
            </div>
          ) : (
            <>
              <Button
                variant="ghost"
                disabled={busy}
                onClick={() => submit("send")}
              >
                <Send size={16} aria-hidden /> 重新发送
              </Button>
              {error && otp.length === codeLength && (
                <Button type="submit" disabled={busy}>
                  <RotateCw size={16} aria-hidden /> 重试
                </Button>
              )}
            </>
          )}
        </div>
      ) : (
        <>
          <Button
            type="submit"
            variant="primary"
            aria-busy={Boolean(working)}
            disabled={busy || !validEmail || (step === "password" && !password)}
          >
            {step === "send" ? "发送验证码" : "登录"}
          </Button>
          <div className="sign-in-methods">
            {methods.includes("password") && methods.includes("email") && (
              <Button
                disabled={busy}
                onClick={() =>
                  changeStep(step === "password" ? "send" : "password")
                }
              >
                {step === "password" ? (
                  <>
                    <Mail size={16} aria-hidden />
                    验证码登录
                  </>
                ) : (
                  <>
                    <KeyRound size={16} aria-hidden />
                    密码登录
                  </>
                )}
              </Button>
            )}
            {social}
          </div>
        </>
      )}
    </form>
  );
}
