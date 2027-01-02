use std::{
    collections::HashMap,
    io,
    net::{IpAddr, UdpSocket},
    sync::Arc,
    thread,
    time::{Duration, Instant, SystemTime, UNIX_EPOCH},
};

use hw_state::{
    Clock, Effect, Event, Notice, Outcome, Picture, Screen, State, Subject, Write, step,
};
use reqwest::RequestBuilder;
use tokio::{
    runtime,
    sync::mpsc::{self, UnboundedReceiver, UnboundedSender},
    task::{AbortHandle, JoinHandle},
    time::{sleep_until, timeout},
};

use crate::{
    address::Address,
    fault::Fault,
    secret::Secret,
    wire::{self, Entry, Got, Link},
};

const CLOCKS_COMPARED: Duration = Duration::from_secs(5);
const PARTING: Duration = Duration::from_secs(10);
const FAREWELL: Duration = Duration::from_secs(4);

#[derive(Debug)]
pub enum News {
    Picture(Arc<Picture>),
    SignedIn,
    SignInFailed { address: Address, fault: Fault },
    Keep { address: Address, session: Secret },
    Forget { address: Address },
    SignedOut { hub_knows: bool },
    Notify(Notice),
    Withdraw(Subject),
    Acted { write: Write, outcome: Outcome },
}

enum Order {
    SignIn {
        address: Address,
        email: String,
        password: Secret,
    },
    Resume {
        address: Address,
        session: Secret,
    },
    SignOut,
    Step(Event),
    Finish(Box<dyn FnOnce() + Send>),
}

enum Arrived {
    Entry(Address, Result<Entry, Fault>),
    Answer {
        id: u32,
        path: String,
        got: Result<Got, Fault>,
    },
    Stream(Event),
    Left {
        hub_knows: bool,
    },
}

#[derive(Clone)]
pub struct Core(UnboundedSender<Order>);

impl Core {
    pub fn start(tell: impl Fn(News) + Send + 'static) -> io::Result<Self> {
        forbid_core_dumps();
        let (orders, queue) = mpsc::unbounded_channel();
        let runtime = runtime::Builder::new_current_thread()
            .enable_all()
            .max_blocking_threads(4)
            .build()?;
        thread::Builder::new()
            .name("hub".into())
            .spawn(move || runtime.block_on(Engine::new(tell).run(queue)))?;
        Ok(Self(orders))
    }

    pub fn sign_in(&self, address: Address, email: String, password: Secret) {
        self.order(Order::SignIn {
            address,
            email,
            password,
        });
    }

    pub fn resume(&self, address: Address, session: Secret) {
        self.order(Order::Resume { address, session });
    }

    pub fn sign_out(&self) {
        self.order(Order::SignOut);
    }

    pub fn show(&self, screen: Option<Screen>) {
        self.order(Order::Step(Event::Show(screen)));
    }

    pub fn act(&self, write: Write) {
        self.order(Order::Step(Event::Act(write)));
    }

    pub fn retry(&self) {
        self.order(Order::Step(Event::Retry));
    }

    pub fn finish(&self, done: impl FnOnce() + Send + 'static) {
        self.order(Order::Finish(Box::new(done)));
    }

    fn order(&self, order: Order) {
        self.0.send(order).ok();
    }
}

#[cfg(unix)]
fn forbid_core_dumps() {
    use rustix::process::{Resource, Rlimit, setrlimit};

    let none = Rlimit {
        current: Some(0),
        maximum: Some(0),
    };
    if let Err(error) = setrlimit(Resource::Core, none) {
        eprintln!("a crash could write a core dump: {error}");
    }
}

#[cfg(not(unix))]
fn forbid_core_dumps() {}

type Here = [Option<IpAddr>; 2];

fn here() -> Here {
    let towards = |from: &str, to: &str| {
        let probe = UdpSocket::bind((from, 0)).ok()?;
        probe.connect((to, 9)).ok()?;
        Some(probe.local_addr().ok()?.ip())
    };
    [
        towards("0.0.0.0", "192.0.2.1"),
        towards("::", "2001:db8::1"),
    ]
}

struct Engine<T> {
    tell: T,
    here: fn() -> Here,
    was_here: Here,
    started: Instant,
    state: State,
    link: Option<Link>,
    arrivals: UnboundedSender<Arrived>,
    arrived: UnboundedReceiver<Arrived>,
    asked: HashMap<u32, AbortHandle>,
    stream: Option<AbortHandle>,
    entering: Option<AbortHandle>,
    leaving: Option<JoinHandle<()>>,
}

impl<T: Fn(News)> Engine<T> {
    fn new(tell: T) -> Self {
        let (arrivals, arrived) = mpsc::unbounded_channel();
        Self {
            tell,
            here,
            was_here: here(),
            started: Instant::now(),
            state: State::default(),
            link: None,
            arrivals,
            arrived,
            asked: HashMap::new(),
            stream: None,
            entering: None,
            leaving: None,
        }
    }

    async fn run(mut self, mut orders: UnboundedReceiver<Order>) {
        loop {
            let wake = self.state.wake_at().map(|ms| {
                let asked = self.started + Duration::from_millis(ms);
                asked.min(Instant::now() + CLOCKS_COMPARED)
            });
            let tick = async {
                match wake {
                    Some(at) => sleep_until(at.into()).await,
                    None => std::future::pending().await,
                }
            };
            tokio::select! {
                order = orders.recv() => match order {
                    Some(Order::Finish(done)) => {
                        if let Some(leaving) = self.leaving.take() {
                            timeout(FAREWELL, leaving).await.ok();
                        }
                        return done();
                    }
                    Some(order) => self.obey(order),
                    None => return,
                },
                Some(arrived) = self.arrived.recv() => self.take_in(arrived),
                () = tick => self.tick(),
            }
        }
    }

    fn tick(&mut self) {
        let here = (self.here)();
        let moved = here != self.was_here && here != [None; 2];
        self.was_here = here;
        self.step(if moved { Event::Woke } else { Event::Tick });
    }

    fn obey(&mut self, order: Order) {
        match order {
            Order::SignIn {
                address,
                email,
                password,
            } => self.sign_in(address, email, password),
            Order::Resume { address, session } => {
                let csrf = Secret::default();
                self.enter(
                    address,
                    Entry {
                        cookie: session,
                        csrf,
                    },
                );
            }
            Order::SignOut => self.sign_out(),
            Order::Step(event) => self.step(event),
            Order::Finish(done) => done(),
        }
    }

    fn take_in(&mut self, arrived: Arrived) {
        match arrived {
            Arrived::Entry(address, entry) => {
                self.entering = None;
                match entry {
                    Ok(entry) => {
                        let session = entry.cookie.clone();
                        self.enter(address.clone(), entry);
                        (self.tell)(News::Keep { address, session });
                        (self.tell)(News::SignedIn);
                    }
                    Err(fault) => (self.tell)(News::SignInFailed { address, fault }),
                }
            }
            Arrived::Answer { id, path, got } => {
                if self.asked.remove(&id).is_none() {
                    return;
                }
                let Some(link) = &mut self.link else { return };
                let reply = match got {
                    Ok(mut got) => {
                        if let Some(cookie) = got.cookie.take() {
                            link.cookie = cookie.clone();
                            (self.tell)(News::Keep {
                                address: link.address.clone(),
                                session: cookie,
                            });
                        }
                        Ok(link.learn(&path, got))
                    }
                    Err(fault) => Err((&fault).into()),
                };
                self.step(Event::Answered { id, reply });
            }
            Arrived::Stream(event) => self.step(event),
            Arrived::Left { hub_knows } => (self.tell)(News::SignedOut { hub_knows }),
        }
    }

    fn sign_in(&mut self, address: Address, email: String, password: Secret) {
        if self.entering.is_some() {
            return;
        }
        let here = self.link.as_ref().filter(|link| link.address == address);
        let old = here.map(|link| link.cookie.clone());
        let arrivals = self.arrivals.clone();
        let entering = tokio::spawn(async move {
            let entry = wire::sign_in(&address, &email, password, old).await;
            arrivals.send(Arrived::Entry(address, entry)).ok();
        });
        self.entering = Some(entering.abort_handle());
    }

    fn enter(&mut self, address: Address, entry: Entry) {
        if self.link.as_ref().is_some_and(|old| old.address != address) {
            self.sign_out();
        }
        self.link = Some(Link::new(address, entry));
        self.step(Event::SignedIn);
    }

    fn sign_out(&mut self) {
        if let Some(entering) = self.entering.take() {
            entering.abort();
        }
        let Some(mut link) = self.link.take() else {
            return;
        };
        self.step(Event::SignedOut);
        (self.tell)(News::Forget {
            address: link.address.clone(),
        });
        let request = link.write("POST", "/api/v1/auth/logout", String::new());
        let arrivals = self.arrivals.clone();
        self.leaving = Some(tokio::spawn(async move {
            let hub_knows = match request.map(wire::ask) {
                Some(answer) => matches!(
                    timeout(PARTING, answer).await,
                    Ok(Ok(got)) if matches!(got.reply.status, 204 | 401)
                ),
                None => false,
            };
            arrivals.send(Arrived::Left { hub_knows }).ok();
        }));
    }

    fn open_stream(&mut self, conn: u32, last_event_id: Option<String>) {
        self.close_stream();
        let arrivals = self.arrivals.clone();
        let hear = move |event| drop(arrivals.send(Arrived::Stream(event)));
        let link = self.link.as_mut();
        match link.and_then(|link| link.stream(last_event_id)) {
            Some(request) => {
                let stream = tokio::spawn(wire::listen(conn, request, hear));
                self.stream = Some(stream.abort_handle());
            }
            None => hear(Event::StreamEnded {
                conn,
                status: None,
                retry_after_seconds: None,
            }),
        }
    }

    fn close_stream(&mut self) {
        if let Some(stream) = self.stream.take() {
            stream.abort();
        }
    }

    fn ask(&mut self, id: u32, path: String, request: Option<RequestBuilder>) {
        let arrivals = self.arrivals.clone();
        let asked = tokio::spawn(async move {
            let got = match request {
                Some(request) => wire::ask(request).await,
                None => Err(Fault::Unreachable),
            };
            arrivals.send(Arrived::Answer { id, path, got }).ok();
        });
        self.asked.insert(id, asked.abort_handle());
    }

    fn step(&mut self, event: Event) {
        let since_1970 = SystemTime::now().duration_since(UNIX_EPOCH);
        let clock = Clock {
            mono_ms: self.started.elapsed().as_millis() as u64,
            wall_ms: since_1970.unwrap_or_default().as_millis() as i64,
        };
        for effect in step(&mut self.state, event, clock) {
            self.perform(effect);
        }
    }

    fn perform(&mut self, effect: Effect) {
        match effect {
            Effect::OpenStream {
                conn,
                last_event_id,
            } => self.open_stream(conn, last_event_id),
            Effect::CloseStream => self.close_stream(),
            Effect::Read { id, path } => {
                let request = self.link.as_mut().and_then(|link| link.read(&path));
                self.ask(id, path, request);
            }
            Effect::Write {
                id,
                method,
                path,
                body,
            } => {
                let link = self.link.as_mut();
                let request = link.and_then(|link| link.write(method, &path, body));
                self.ask(id, path, request);
            }
            Effect::Cancel { id } => {
                if let Some(asked) = self.asked.remove(&id) {
                    asked.abort();
                }
            }
            Effect::DropConnections => {
                if let Some(link) = &mut self.link {
                    link.use_new_connections();
                }
            }
            Effect::Acted { write, outcome } => (self.tell)(News::Acted { write, outcome }),
            Effect::Notify(notice) => (self.tell)(News::Notify(notice)),
            Effect::Withdraw(subject) => (self.tell)(News::Withdraw(subject)),
            Effect::Changed => (self.tell)(News::Picture(self.state.picture())),
        }
    }
}

#[cfg(test)]
mod tests;
