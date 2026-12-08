import { connection } from "next/server";
import { resolvePlatformUrl } from "@/config/runtime-urls";
import LoginClient from "./login-client";

export default async function Page() {
  await connection();
  return <LoginClient platformUrl={resolvePlatformUrl(process.env)} />;
}
