import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { SignInPanel } from "@/app/account/sign-in";
import { googleSignInEnabled } from "@/lib/google-oauth";

const noop = async () => {};

describe("googleSignInEnabled", () => {
  it("is false when the client id is unset", () => {
    expect(googleSignInEnabled(undefined)).toBe(false);
  });

  it("is false for an empty / whitespace client id", () => {
    expect(googleSignInEnabled("")).toBe(false);
    expect(googleSignInEnabled("   ")).toBe(false);
  });

  it("is false for the phase0 placeholder seed", () => {
    expect(googleSignInEnabled("phase0-placeholder")).toBe(false);
    expect(googleSignInEnabled("  phase0-placeholder  ")).toBe(false);
    expect(googleSignInEnabled("PHASE0-PLACEHOLDER")).toBe(false);
  });

  it("is true for a real-looking Google client id", () => {
    expect(
      googleSignInEnabled("123456789-abcdef.apps.googleusercontent.com"),
    ).toBe(true);
  });
});

describe("SignInPanel", () => {
  it("hides the Google button when Google is not configured", () => {
    render(
      <SignInPanel
        signInWithGoogle={noop}
        signInWithEmail={noop}
        googleEnabled={false}
      />,
    );
    expect(screen.queryByText("Continue with Google")).not.toBeInTheDocument();
    // magic-link path is always present and working
    expect(screen.getByText("Send magic link")).toBeInTheDocument();
    expect(screen.getByLabelText("Email")).toBeInTheDocument();
  });

  it("shows the Google button when Google is configured", () => {
    render(
      <SignInPanel
        signInWithGoogle={noop}
        signInWithEmail={noop}
        googleEnabled={true}
      />,
    );
    expect(screen.getByText("Continue with Google")).toBeInTheDocument();
    expect(screen.getByText("Send magic link")).toBeInTheDocument();
  });

  it("defaults to showing the Google button when the flag is omitted", () => {
    render(<SignInPanel signInWithGoogle={noop} signInWithEmail={noop} />);
    expect(screen.getByText("Continue with Google")).toBeInTheDocument();
    expect(screen.getByText(/Sign in with Google or email — your role/)).toBeInTheDocument();
  });

  it("has Google and Apple above the form, each only when it works", () => {
    const { rerender } = render(<SignInPanel signInWithGoogle={noop} signInWithEmail={noop} />);
    expect(screen.queryByRole("button", { name: "Continue with Apple" })).not.toBeInTheDocument();
    rerender(<SignInPanel signInWithGoogle={noop} signInWithEmail={noop} signInWithApple={noop} appleEnabled />);
    const form = screen.getByLabelText("Email");
    for (const name of ["Continue with Google", "Continue with Apple"]) {
      const button = screen.getByRole("button", { name });
      expect(form.compareDocumentPosition(button)).toBe(Node.DOCUMENT_POSITION_PRECEDING);
    }
    expect(screen.getByText(/Sign in with Google or Apple or email — your role/)).toBeInTheDocument();
  });

  it("does not show what somebody can do otherwise as an error", () => {
    const { rerender } = render(<SignInPanel signInWithGoogle={noop} signInWithEmail={noop} message="Do this." />);
    expect(screen.getByRole("alert").className).toContain("destructive");
    rerender(<SignInPanel signInWithGoogle={noop} signInWithEmail={noop} message="Do this." calm />);
    expect(screen.getByRole("alert").className).not.toContain("destructive");
  });

  it("shows the button of the organization, and only the ways that work", () => {
    render(
      <SignInPanel
        signInWithGoogle={noop}
        signInWithEmail={noop}
        googleEnabled={false}
        organization="Sign in with Example"
        signInWithOrganization={noop}
        emailEnabled={false}
      />,
    );
    expect(screen.getByRole("button", { name: "Sign in with Example" })).toBeInTheDocument();
    expect(screen.queryByLabelText("Email")).not.toBeInTheDocument();
    expect(screen.getByText(/Sign in with your organization — your role/)).toBeInTheDocument();
  });

  it("says while the website is closed where somebody new asks, below the form", () => {
    const { rerender } = render(<SignInPanel signInWithGoogle={noop} signInWithEmail={noop} />);
    expect(screen.queryByText(/by invitation/)).not.toBeInTheDocument();
    rerender(<SignInPanel signInWithGoogle={noop} signInWithEmail={noop} invitedOnly />);
    const words = screen.getByText(/New here\? ioGrid is open by invitation/);
    expect(screen.getByLabelText("Email").compareDocumentPosition(words)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
    expect(screen.getByRole("link", { name: "Ask for an invitation" })).toHaveAttribute("href", "/beta");
  });
});
