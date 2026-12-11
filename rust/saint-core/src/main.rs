use std::io;

fn main() {
    if saint_core::protocol::serve(io::stdin().lock(), io::stdout().lock()).is_err() {
        eprintln!("saint-core: transport failure");
        std::process::exit(1);
    }
}
