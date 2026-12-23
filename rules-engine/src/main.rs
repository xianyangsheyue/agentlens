use agentlens_rules_engine::{
    ConcurrentReplayConfig, PolicySpec, RulesEngine, Trace, Verdict, run_concurrent_replay,
};
use std::env;
use std::fs;
use std::io::{self, Read};
use std::process;
use tokio_util::sync::CancellationToken;

#[tokio::main]
async fn main() {
    let args: Vec<String> = env::args().skip(1).collect();
    let mut mode = "audit";
    let mut input_path: Option<String> = None;
    let mut policy_path: Option<String> = None;
    let mut fail_on_block = false;
    let mut concurrency: usize = 8;
    let mut queue_capacity: usize = 16;
    let mut database_url: Option<String> = None;
    let mut sink_delay_us: u64 = 0;

    let mut i = 0;
    while i < args.len() {
        match args[i].as_str() {
            "audit" => {
                mode = "audit";
                i += 1;
            }
            "audit-batch" => {
                mode = "audit-batch";
                i += 1;
            }
            "replay-batch" => {
                mode = "replay-batch";
                i += 1;
            }
            "--input" | "-i" => {
                i += 1;
                input_path = Some(next_arg(&args, i, "--input"));
                i += 1;
            }
            "--policy" | "-p" => {
                i += 1;
                policy_path = Some(next_arg(&args, i, "--policy"));
                i += 1;
            }
            "--concurrency" | "-c" => {
                i += 1;
                let v = next_arg(&args, i, "--concurrency");
                concurrency = v.parse().unwrap_or_else(|_| {
                    eprintln!("invalid --concurrency: {}", v);
                    process::exit(1);
                });
                i += 1;
            }
            "--queue-size" | "-q" => {
                i += 1;
                let v = next_arg(&args, i, "--queue-size");
                queue_capacity = v.parse().unwrap_or_else(|_| {
                    eprintln!("invalid --queue-size: {}", v);
                    process::exit(1);
                });
                i += 1;
            }
            "--database-url" => {
                i += 1;
                database_url = Some(next_arg(&args, i, "--database-url"));
                i += 1;
            }
            "--sink-delay-us" => {
                i += 1;
                let v = next_arg(&args, i, "--sink-delay-us");
                sink_delay_us = v.parse().unwrap_or_else(|_| {
                    eprintln!("invalid --sink-delay-us: {}", v);
                    process::exit(1);
                });
                i += 1;
            }
            "--fail-on-block" => {
                fail_on_block = true;
                i += 1;
            }
            "--help" | "-h" => {
                print_usage();
                return;
            }
            other => {
                eprintln!("unknown argument: {}", other);
                print_usage();
                process::exit(1);
            }
        }
    }

    let policy_spec = match &policy_path {
        Some(path) => match PolicySpec::from_file(path) {
            Ok(spec) => Some(spec),
            Err(e) => {
                eprintln!("failed to load policy spec: {}", e);
                process::exit(1);
            }
        },
        None => None,
    };

    let raw_json = match input_path {
        Some(path) => match fs::read_to_string(&path) {
            Ok(s) => s,
            Err(e) => {
                eprintln!("failed to read input file {}: {}", path, e);
                process::exit(1);
            }
        },
        None => {
            let mut buf = String::new();
            if let Err(e) = io::stdin().read_to_string(&mut buf) {
                eprintln!("failed to read trace JSON from stdin: {}", e);
                process::exit(1);
            }
            buf
        }
    };
    let raw_json = raw_json.trim_start_matches('\u{feff}');

    if mode == "replay-batch" {
        let traces: Vec<Trace> = match serde_json::from_str(raw_json) {
            Ok(t) => t,
            Err(e) => {
                eprintln!("invalid trace array JSON: {}", e);
                process::exit(1);
            }
        };

        let cancel = CancellationToken::new();
        let ctrl_c_token = cancel.clone();
        tokio::spawn(async move {
            if tokio::signal::ctrl_c().await.is_ok() {
                ctrl_c_token.cancel();
            }
        });

        let cfg = ConcurrentReplayConfig {
            concurrency,
            queue_capacity,
            database_url,
            policy_spec,
            sink_delay_us,
        };

        match run_concurrent_replay(traces, cfg, cancel).await {
            Ok((summary, _)) => {
                match serde_json::to_string_pretty(&summary) {
                    Ok(out) => println!("{}", out),
                    Err(e) => {
                        eprintln!("failed to serialize summary: {}", e);
                        process::exit(1);
                    }
                }
                if summary.out_of_order_steps > 0 {
                    process::exit(3);
                }
                if fail_on_block && summary.block_count > 0 {
                    process::exit(2);
                }
            }
            Err(e) => {
                eprintln!("concurrent replay failed: {}", e);
                process::exit(1);
            }
        }
        return;
    }

    let engine = match policy_spec {
        Some(spec) => RulesEngine::from_spec(spec),
        None => RulesEngine::with_default_rules(),
    };

    if mode == "audit-batch" {
        let traces: Vec<Trace> = match serde_json::from_str(raw_json) {
            Ok(t) => t,
            Err(e) => {
                eprintln!("invalid trace array JSON: {}", e);
                process::exit(1);
            }
        };
        let results = engine.evaluate_batch(&traces);
        match serde_json::to_string(&results) {
            Ok(out) => println!("{}", out),
            Err(e) => {
                eprintln!("failed to serialize batch results: {}", e);
                process::exit(1);
            }
        }
        if fail_on_block && results.iter().any(|r| r.verdict == Verdict::Block) {
            process::exit(2);
        }
        return;
    }

    let trace: Trace = match serde_json::from_str(raw_json) {
        Ok(t) => t,
        Err(e) => {
            eprintln!("invalid trace JSON: {}", e);
            process::exit(1);
        }
    };

    let result = engine.evaluate(&trace);
    match serde_json::to_string_pretty(&result) {
        Ok(out) => println!("{}", out),
        Err(e) => {
            eprintln!("failed to serialize AuditResult: {}", e);
            process::exit(1);
        }
    }

    if fail_on_block && result.verdict == Verdict::Block {
        process::exit(2);
    }
}

fn next_arg(args: &[String], idx: usize, flag: &str) -> String {
    if idx >= args.len() {
        eprintln!("missing value for {}", flag);
        process::exit(1);
    }
    args[idx].clone()
}

fn print_usage() {
    eprintln!(
        "agentlens-rules-engine (v0.9 Data-Driven Policy Engine)\n\n\
         Usage:\n  \
         agentlens-rules-engine audit        [--policy policies/deploy.json] [--input trace.json] [--fail-on-block]\n  \
         agentlens-rules-engine audit-batch  [--policy policies/deploy.json] [--input traces.json] [--fail-on-block]\n  \
         agentlens-rules-engine replay-batch [--policy policies/deploy.json] [--input traces.json] [--concurrency 1|8|32]"
    );
}
